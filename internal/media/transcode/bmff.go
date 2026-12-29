package transcode

import (
	"encoding/binary"
	"io"
	"math"
	"os"
)

const (
	bmffMaxDepth = 16
	bmffMaxBoxes = 4096
)

type boxHeader struct {
	typ     string
	dataOff int64
	dataEnd int64
	nextOff int64
}

func readBoxHeader(r io.ReaderAt, off, limit int64) (boxHeader, bool) {
	if off < 0 || off+8 > limit {
		return boxHeader{}, false
	}
	var hdr [16]byte
	if _, err := r.ReadAt(hdr[:8], off); err != nil {
		return boxHeader{}, false
	}
	boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
	boxType := string(hdr[4:8])
	headerLen := int64(8)

	switch boxSize {
	case 0:
		boxSize = limit - off
	case 1:
		if off+16 > limit {
			return boxHeader{}, false
		}
		if _, err := r.ReadAt(hdr[8:16], off+8); err != nil {
			return boxHeader{}, false
		}
		u := binary.BigEndian.Uint64(hdr[8:16])
		if u > math.MaxInt64 {
			return boxHeader{}, false
		}
		boxSize = int64(u)
		headerLen = 16
	}
	if boxSize < headerLen || off+boxSize > limit {
		return boxHeader{}, false
	}
	return boxHeader{
		typ:     boxType,
		dataOff: off + headerLen,
		dataEnd: off + boxSize,
		nextOff: off + boxSize,
	}, true
}

// scanBMFF inspects an ISO-BMFF file (MP4/MOV) in pure Go to determine whether
// moov precedes mdat (fastStart) and whether any elst (edit list) box exists.
func scanBMFF(path string) (fastStart, hasEditList bool) {
	// #nosec G304 -- path is validated as a clean regular file path before calling scanBMFF.
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return false, false
	}
	return scanBMFFReader(f, fi.Size())
}

func scanBMFFReader(r io.ReaderAt, size int64) (fastStart, hasEditList bool) {
	if r == nil || size < 16 {
		return false, false
	}
	var (
		moovOff  int64 = -1
		mdatOff  int64 = -1
		boxCount int
	)
	for off := int64(0); off < size && boxCount < bmffMaxBoxes; boxCount++ {
		b, ok := readBoxHeader(r, off, size)
		if !ok {
			break
		}
		switch b.typ {
		case "moov":
			if moovOff < 0 {
				moovOff = off
			}
			if scanContainerForElst(r, b.dataOff, b.dataEnd, 0, &boxCount) {
				hasEditList = true
			}
		case "mdat":
			if mdatOff < 0 {
				mdatOff = off
			}
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
	fastStart = moovOff >= 0 && (mdatOff < 0 || moovOff < mdatOff)
	return fastStart, hasEditList
}

func scanContainerForElst(r io.ReaderAt, start, end int64, depth int, boxCount *int) bool {
	if depth >= bmffMaxDepth || *boxCount >= bmffMaxBoxes {
		return false
	}
	for off := start; off < end && *boxCount < bmffMaxBoxes; {
		*boxCount++
		b, ok := readBoxHeader(r, off, end)
		if !ok {
			break
		}
		switch b.typ {
		case "elst":
			return true
		case "trak", "edts", "mdia", "minf":
			if scanContainerForElst(r, b.dataOff, b.dataEnd, depth+1, boxCount) {
				return true
			}
		}
		if b.nextOff <= off {
			break
		}
		off = b.nextOff
	}
	return false
}
