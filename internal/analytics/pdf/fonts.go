package pdf

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"sync"
)

//go:embed fonts/IstokWeb-Regular.ttf.gz
var embeddedRegularGZ []byte

//go:embed fonts/IstokWeb-Bold.ttf.gz
var embeddedBoldGZ []byte

var (
	fontsOnce    sync.Once
	regularBytes []byte
	boldBytes    []byte
	fontsErr     error
)

func loadEmbeddedFonts() (regular, bold []byte, err error) {
	fontsOnce.Do(func() {
		regularBytes, fontsErr = gunzipBytes(embeddedRegularGZ)
		if fontsErr != nil {
			fontsErr = fmt.Errorf("decompress regular font: %w", fontsErr)
			return
		}
		boldBytes, fontsErr = gunzipBytes(embeddedBoldGZ)
		if fontsErr != nil {
			fontsErr = fmt.Errorf("decompress bold font: %w", fontsErr)
			return
		}
	})
	return regularBytes, boldBytes, fontsErr
}

func gunzipBytes(gz []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	// Cap decompressed font size at 4 MiB as a safety guard.
	return io.ReadAll(io.LimitReader(r, 4<<20))
}
