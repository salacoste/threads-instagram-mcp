package media_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
)

func minimalMP4Bytes() []byte {
	// Minimal ISO BMFF ftyp box with major brand "isom".
	return []byte{
		0x00, 0x00, 0x00, 0x18,
		'f', 't', 'y', 'p',
		'i', 's', 'o', 'm',
		0x00, 0x00, 0x02, 0x00,
		'i', 's', 'o', 'm',
		'm', 'p', '4', '1',
	}
}

func minimalMOVBytes() []byte {
	// Minimal QuickTime ftyp box with major brand "qt  ".
	return []byte{
		0x00, 0x00, 0x00, 0x14,
		'f', 't', 'y', 'p',
		'q', 't', ' ', ' ',
		0x20, 0x05, 0x03, 0x00,
		'q', 't', ' ', ' ',
	}
}

func TestInspectLocalVideoFile_LocalMode_MP4AndMOV(t *testing.T) {
	dir := t.TempDir()

	mp4Path := filepath.Join(dir, "reel.mp4")
	if err := os.WriteFile(mp4Path, minimalMP4Bytes(), 0o600); err != nil {
		t.Fatalf("write mp4: %v", err)
	}
	info, err := media.InspectLocalVideoFile(mp4Path, false, media.MaxVideoBytes)
	if err != nil {
		t.Fatalf("InspectLocalVideoFile(mp4): %v", err)
	}
	if info.Format != media.FormatMP4 || info.ContentType != "video/mp4" || info.Size != int64(len(minimalMP4Bytes())) {
		t.Errorf("unexpected mp4 info: %+v", info)
	}

	movPath := filepath.Join(dir, "clip.mov")
	if err := os.WriteFile(movPath, minimalMOVBytes(), 0o600); err != nil {
		t.Fatalf("write mov: %v", err)
	}
	movInfo, err := media.InspectLocalVideoFile("file://"+movPath, false, media.MaxVideoBytes)
	if err != nil {
		t.Fatalf("InspectLocalVideoFile(mov): %v", err)
	}
	if movInfo.Format != media.FormatMOV || movInfo.ContentType != "video/quicktime" {
		t.Errorf("unexpected mov info: %+v", movInfo)
	}
}

func TestInspectLocalVideoFile_RemoteModeHardBlock(t *testing.T) {
	// Even for a nonexistent path, remote mode MUST fail immediately with CodeInvalidArgument
	// (not CodeNotFound) before touching the filesystem (NFR-29-2).
	_, err := media.InspectLocalVideoFile("/definitely/does/not/exist.mp4", true, media.MaxVideoBytes)
	if err == nil {
		t.Fatalf("expected error in remote mode, got nil")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeInvalidArgument {
		t.Fatalf("err = %v, want CodeInvalidArgument", err)
	}
}

func TestInspectLocalVideoFile_RejectsNonVideoFile(t *testing.T) {
	dir := t.TempDir()
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("not a video file at all"), 0o600); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	_, err := media.InspectLocalVideoFile(txtPath, false, media.MaxVideoBytes)
	if err == nil {
		t.Fatalf("expected error for non-video file")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeMediaInvalid {
		t.Fatalf("err = %v, want CodeMediaInvalid", err)
	}
}
