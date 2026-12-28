package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"time"
)

const (
	maxBoxDepth = 16
	maxBoxCount = 4096
)

// InspectBytes is a convenience wrapper around Inspect for in-memory slices.
func InspectBytes(data []byte) (MediaMeta, error) {
	return Inspect(bytes.NewReader(data), int64(len(data)))
}

// Inspect sniffs container format, codec, dimensions, and duration strictly from
// the media bytes (never trusting file extensions or declared Content-Type).
// Truncated or unrecognized bytes return CodeMediaInvalid{constraint="format"}
// and never panic.
func Inspect(r io.ReaderAt, size int64) (MediaMeta, error) {
	if r == nil || size < 4 {
		return MediaMeta{}, mediaInvalid(
			"format",
			"jpeg|png|mp4|mov",
			"unknown",
			"media input is empty or truncated; provide a valid file because media is not transcoded",
		)
	}

	var head [64]byte
	headLen := min(size, int64(len(head)))
	n, err := r.ReadAt(head[:headLen], 0)
	if err != nil && err != io.EOF {
		return MediaMeta{}, mediaInvalid(
			"format",
			"jpeg|png|mp4|mov",
			"unknown",
			"media header could not be read; media is not transcoded",
		)
	}
	sig := head[:n]

	switch {
	case len(sig) >= 3 && sig[0] == 0xFF && sig[1] == 0xD8 && sig[2] == 0xFF:
		return inspectJPEG(r, size)
	case len(sig) >= 8 && bytes.Equal(sig[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}):
		return inspectPNG(r, size)
	case len(sig) >= 6 && (bytes.Equal(sig[:6], []byte("GIF87a")) || bytes.Equal(sig[:6], []byte("GIF89a"))):
		return inspectGIF(sig, size)
	case len(sig) >= 12 && bytes.Equal(sig[:4], []byte("RIFF")) && bytes.Equal(sig[8:12], []byte("WEBP")):
		return inspectWebP(r, size)
	case len(sig) >= 12 && bytes.Equal(sig[4:8], []byte("ftyp")):
		return inspectISOBMFF(r, size)
	default:
		return MediaMeta{}, mediaInvalid(
			"format",
			"jpeg|png|mp4|mov",
			"unknown",
			"unrecognized media magic bytes; provide JPEG, PNG, MP4, or MOV because media is not transcoded",
		)
	}
}

func inspectJPEG(r io.ReaderAt, size int64) (MediaMeta, error) {
	sr := io.NewSectionReader(r, 0, size)
	cfg, err := jpeg.DecodeConfig(sr)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return MediaMeta{}, mediaInvalid(
			"format",
			"jpeg",
			"corrupt_jpeg",
			"invalid or truncated JPEG header; provide a valid JPEG because media is not transcoded",
		)
	}
	return MediaMeta{
		Format:      FormatJPEG,
		ContentType: "image/jpeg",
		Bytes:       size,
		Width:       cfg.Width,
		Height:      cfg.Height,
	}, nil
}

func inspectPNG(r io.ReaderAt, size int64) (MediaMeta, error) {
	sr := io.NewSectionReader(r, 0, size)
	cfg, err := png.DecodeConfig(sr)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return MediaMeta{}, mediaInvalid(
			"format",
			"png",
			"corrupt_png",
			"invalid or truncated PNG header; provide a valid PNG because media is not transcoded",
		)
	}
	return MediaMeta{
		Format:      FormatPNG,
		ContentType: "image/png",
		Bytes:       size,
		Width:       cfg.Width,
		Height:      cfg.Height,
	}, nil
}

func inspectGIF(sig []byte, size int64) (MediaMeta, error) {
	if len(sig) < 10 {
		return MediaMeta{}, mediaInvalid(
			"format",
			"jpeg|png",
			"corrupt_gif",
			"truncated GIF header; media is not transcoded",
		)
	}
	w := int(binary.LittleEndian.Uint16(sig[6:8]))
	h := int(binary.LittleEndian.Uint16(sig[8:10]))
	return MediaMeta{
		Format:      FormatGIF,
		ContentType: "image/gif",
		Bytes:       size,
		Width:       w,
		Height:      h,
	}, nil
}

func inspectWebP(r io.ReaderAt, size int64) (MediaMeta, error) {
	var hdr [30]byte
	readLen := min(size, int64(len(hdr)))
	n, err := r.ReadAt(hdr[:readLen], 0)
	if err != nil && err != io.EOF {
		return MediaMeta{}, mediaInvalid("format", "jpeg|png", "corrupt_webp", "invalid WebP header; media is not transcoded")
	}
	buf := hdr[:n]
	var w, h int
	if len(buf) >= 30 {
		chunk := string(buf[12:16])
		switch chunk {
		case "VP8X":
			w = int(uint32(buf[24])|uint32(buf[25])<<8|uint32(buf[26])<<16) + 1
			h = int(uint32(buf[27])|uint32(buf[28])<<8|uint32(buf[29])<<16) + 1
		case "VP8 ":
			if buf[23] == 0x9D && buf[24] == 0x01 && buf[25] == 0x2A {
				w = int(binary.LittleEndian.Uint16(buf[26:28]) & 0x3FFF)
				h = int(binary.LittleEndian.Uint16(buf[28:30]) & 0x3FFF)
			}
		case "VP8L":
			if buf[20] == 0x2F {
				bits := binary.LittleEndian.Uint32(buf[21:25])
				w = int(bits&0x3FFF) + 1
				h = int((bits>>14)&0x3FFF) + 1
			}
		}
	}
	return MediaMeta{
		Format:      FormatWebP,
		ContentType: "image/webp",
		Bytes:       size,
		Width:       w,
		Height:      h,
	}, nil
}

type bmffBox struct {
	typ     string
	dataOff int64
	dataEnd int64
	nextOff int64
}

func readBoxHeader(r io.ReaderAt, off, limit int64) (bmffBox, bool) {
	if off < 0 || off+8 > limit {
		return bmffBox{}, false
	}
	var hdr [16]byte
	if _, err := r.ReadAt(hdr[:8], off); err != nil {
		return bmffBox{}, false
	}
	boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
	boxType := string(hdr[4:8])
	headerLen := int64(8)

	switch boxSize {
	case 0:
		boxSize = limit - off
	case 1:
		if off+16 > limit {
			return bmffBox{}, false
		}
		if _, err := r.ReadAt(hdr[8:16], off+8); err != nil {
			return bmffBox{}, false
		}
		u := binary.BigEndian.Uint64(hdr[8:16])
		if u > math.MaxInt64 {
			return bmffBox{}, false
		}
		boxSize = int64(u)
		headerLen = 16
	}

	if boxSize < headerLen || off+boxSize > limit {
		return bmffBox{}, false
	}
	return bmffBox{
		typ:     boxType,
		dataOff: off + headerLen,
		dataEnd: off + boxSize,
		nextOff: off + boxSize,
	}, true
}

func inspectISOBMFF(r io.ReaderAt, size int64) (MediaMeta, error) {
	ftyp, ok := readBoxHeader(r, 0, size)
	if !ok || ftyp.typ != "ftyp" || ftyp.dataEnd-ftyp.dataOff < 8 {
		return MediaMeta{}, mediaInvalid("format", "mp4|mov", "corrupt_isobmff", "invalid ISO-BMFF ftyp box; media is not transcoded")
	}

	ftypLen := min(ftyp.dataEnd-ftyp.dataOff, int64(256))
	ftypBuf := make([]byte, ftypLen)
	if _, err := r.ReadAt(ftypBuf, ftyp.dataOff); err != nil && err != io.EOF {
		return MediaMeta{}, mediaInvalid("format", "mp4|mov", "corrupt_isobmff", "unable to read ftyp box; media is not transcoded")
	}
	majorBrand := string(ftypBuf[0:4])
	var brands []string
	brands = append(brands, majorBrand)
	for i := 8; i+4 <= len(ftypBuf); i += 4 {
		brands = append(brands, string(ftypBuf[i:i+4]))
	}

	format, contentType := classifyISOBMFFBrands(majorBrand, brands)
	if format == "" {
		return MediaMeta{}, mediaInvalid("format", "mp4|mov", majorBrand, fmt.Sprintf("unsupported ISO-BMFF brand %q; media is not transcoded", majorBrand))
	}
	if format == FormatHEIC {
		return MediaMeta{
			Format:      FormatHEIC,
			ContentType: contentType,
			Bytes:       size,
		}, nil
	}

	meta := MediaMeta{
		Format:      format,
		ContentType: contentType,
		Bytes:       size,
	}

	boxCount := 0
	foundMoov := false
	for off := ftyp.nextOff; off < size && boxCount < maxBoxCount; boxCount++ {
		b, ok := readBoxHeader(r, off, size)
		if !ok {
			break
		}
		if b.typ == "moov" {
			foundMoov = true
			parseMoov(r, b.dataOff, b.dataEnd, &meta, 0, &boxCount)
			break
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}

	if !foundMoov {
		return MediaMeta{}, mediaInvalid("format", "mp4|mov", "corrupt_"+format, "ISO-BMFF container is missing moov box; media is not transcoded")
	}
	return meta, nil
}

func classifyISOBMFFBrands(major string, brands []string) (string, string) {
	isHEIC := func(b string) bool {
		switch b {
		case "heic", "heix", "hevc", "hevx", "mif1", "msf1":
			return true
		default:
			return false
		}
	}
	if isHEIC(major) {
		return FormatHEIC, "image/heic"
	}
	if major == "qt  " {
		return FormatMOV, "video/quicktime"
	}
	for _, b := range brands {
		if isHEIC(b) {
			return FormatHEIC, "image/heic"
		}
	}
	for _, b := range brands {
		if b == "qt  " {
			return FormatMOV, "video/quicktime"
		}
	}
	switch major {
	case "isom", "iso2", "mp41", "mp42", "avc1", "M4V ", "f4v ", "dash":
		return FormatMP4, "video/mp4"
	}
	for _, b := range brands {
		switch b {
		case "isom", "iso2", "mp41", "mp42", "avc1", "M4V ":
			return FormatMP4, "video/mp4"
		}
	}
	return "", ""
}

func parseMoov(r io.ReaderAt, start, end int64, meta *MediaMeta, depth int, boxCount *int) {
	if depth >= maxBoxDepth {
		return
	}
	for off := start; off < end && *boxCount < maxBoxCount; *boxCount++ {
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		switch b.typ {
		case "mvhd":
			if dur, ok := parseMvhd(r, b.dataOff, b.dataEnd); ok {
				meta.Duration = dur
			}
		case "trak":
			parseTrak(r, b.dataOff, b.dataEnd, meta, depth+1, boxCount)
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
}

func parseMvhd(r io.ReaderAt, start, end int64) (time.Duration, bool) {
	if end-start < 20 {
		return 0, false
	}
	var buf [32]byte
	readLen := min(end-start, int64(len(buf)))
	if _, err := r.ReadAt(buf[:readLen], start); err != nil && err != io.EOF {
		return 0, false
	}
	version := buf[0]
	var timescale uint64
	var duration uint64
	switch version {
	case 0:
		if readLen < 20 {
			return 0, false
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[12:16]))
		duration = uint64(binary.BigEndian.Uint32(buf[16:20]))
	case 1:
		if readLen < 32 {
			return 0, false
		}
		timescale = uint64(binary.BigEndian.Uint32(buf[20:24]))
		duration = binary.BigEndian.Uint64(buf[24:32])
	default:
		return 0, false
	}
	if timescale == 0 {
		return 0, false
	}
	secs := float64(duration) / float64(timescale)
	if math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 {
		return 0, false
	}
	maxSecs := float64(math.MaxInt64) / float64(time.Second)
	if secs >= maxSecs {
		return time.Duration(math.MaxInt64), true
	}
	return time.Duration(math.Round(secs * float64(time.Second))), true
}

func parseTrak(r io.ReaderAt, start, end int64, meta *MediaMeta, depth int, boxCount *int) {
	if depth >= maxBoxDepth {
		return
	}
	var tkWidth, tkHeight int
	var trackKind string
	var codec string
	var stsdWidth, stsdHeight int

	for off := start; off < end && *boxCount < maxBoxCount; *boxCount++ {
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		switch b.typ {
		case "tkhd":
			w, h := parseTkhd(r, b.dataOff, b.dataEnd)
			if w > 0 && h > 0 {
				tkWidth, tkHeight = w, h
			}
		case "mdia":
			k, c, sw, sh := parseMdia(r, b.dataOff, b.dataEnd, depth+1, boxCount)
			if k != "" {
				trackKind = k
			}
			if c != "" {
				codec = c
			}
			if sw > 0 && sh > 0 {
				stsdWidth, stsdHeight = sw, sh
			}
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}

	switch trackKind {
	case "soun":
		if codec != "" && meta.AudioCodec == "" {
			meta.AudioCodec = codec
		}
	case "vide":
		if codec != "" {
			meta.Codec = codec
		}
		switch {
		case stsdWidth > 0 && stsdHeight > 0:
			meta.Width, meta.Height = stsdWidth, stsdHeight
		case tkWidth > 0 && tkHeight > 0:
			meta.Width, meta.Height = tkWidth, tkHeight
		}
	default:
		if codec != "" && meta.Codec == "" {
			meta.Codec = codec
			switch {
			case stsdWidth > 0 && stsdHeight > 0:
				meta.Width, meta.Height = stsdWidth, stsdHeight
			case tkWidth > 0 && tkHeight > 0:
				meta.Width, meta.Height = tkWidth, tkHeight
			}
		}
	}
}

func parseTkhd(r io.ReaderAt, start, end int64) (int, int) {
	if end-start < 84 {
		return 0, 0
	}
	var buf [96]byte
	readLen := min(end-start, int64(len(buf)))
	if _, err := r.ReadAt(buf[:readLen], start); err != nil && err != io.EOF {
		return 0, 0
	}
	version := buf[0]
	var wOff, hOff int
	switch version {
	case 0:
		if readLen < 84 {
			return 0, 0
		}
		wOff, hOff = 76, 80
	case 1:
		if readLen < 96 {
			return 0, 0
		}
		wOff, hOff = 88, 92
	default:
		return 0, 0
	}
	w := int(binary.BigEndian.Uint32(buf[wOff:wOff+4]) >> 16)
	h := int(binary.BigEndian.Uint32(buf[hOff:hOff+4]) >> 16)
	return w, h
}

func parseMdia(r io.ReaderAt, start, end int64, depth int, boxCount *int) (trackKind, codec string, width, height int) {
	if depth >= maxBoxDepth {
		return "", "", 0, 0
	}
	for off := start; off < end && *boxCount < maxBoxCount; *boxCount++ {
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		switch b.typ {
		case "hdlr":
			if b.dataEnd-b.dataOff >= 12 {
				var buf [12]byte
				if _, err := r.ReadAt(buf[:], b.dataOff); err == nil {
					trackKind = string(buf[8:12])
				}
			}
		case "minf":
			c, sw, sh := parseMinf(r, b.dataOff, b.dataEnd, depth+1, boxCount)
			if c != "" {
				codec = c
			}
			if sw > 0 && sh > 0 {
				width, height = sw, sh
			}
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
	return trackKind, codec, width, height
}

func parseMinf(r io.ReaderAt, start, end int64, depth int, boxCount *int) (codec string, width, height int) {
	if depth >= maxBoxDepth {
		return "", 0, 0
	}
	for off := start; off < end && *boxCount < maxBoxCount; *boxCount++ {
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		if b.typ == "stbl" {
			return parseStbl(r, b.dataOff, b.dataEnd, depth+1, boxCount)
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
	return "", 0, 0
}

func parseStbl(r io.ReaderAt, start, end int64, depth int, boxCount *int) (codec string, width, height int) {
	if depth >= maxBoxDepth {
		return "", 0, 0
	}
	for off := start; off < end && *boxCount < maxBoxCount; *boxCount++ {
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		if b.typ == "stsd" {
			return parseStsd(r, b.dataOff, b.dataEnd)
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
	return "", 0, 0
}

func parseStsd(r io.ReaderAt, start, end int64) (codec string, width, height int) {
	// FullBox header (4) + entry_count (4) = 8 bytes before first SampleEntry box.
	if end-start < 16 {
		return "", 0, 0
	}
	entry, ok := readBoxHeader(r, start+8, end)
	if !ok {
		return "", 0, 0
	}
	codec = mapCodecFourCC(entry.typ)
	if entry.dataEnd-entry.dataOff >= 28 {
		var buf [28]byte
		if _, err := r.ReadAt(buf[:], entry.dataOff); err == nil {
			width = int(binary.BigEndian.Uint16(buf[24:26]))
			height = int(binary.BigEndian.Uint16(buf[26:28]))
		}
	}
	return codec, width, height
}

func mapCodecFourCC(fourcc string) string {
	switch fourcc {
	case "avc1", "avc2", "avc3", "avc4":
		return CodecH264
	case "hvc1", "hev1":
		return CodecHEVC
	case "vp08", "vp09":
		return CodecVP9
	case "av01":
		return CodecAV1
	case "mp4a":
		return CodecAAC
	default:
		return fourcc
	}
}
