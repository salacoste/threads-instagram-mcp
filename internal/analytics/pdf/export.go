package pdf

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

// WriteConfinedPDF atomically writes pdfBytes to relPath inside exportRoot using
// os.OpenRoot confinement (0600 permissions). Rejects absolute paths, ".." traversal,
// Windows drive letters, non-.pdf extensions, and symlinks escaping exportRoot.
func WriteConfinedPDF(exportRoot, relPath string, pdfBytes []byte) (string, error) {
	if strings.TrimSpace(exportRoot) == "" {
		return "", errs.InvalidArgument("output_path", "media-kit export root is not configured")
	}
	cleanRel, err := validateConfinedPDFRelPath(relPath)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(exportRoot, 0o700); err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to create export directory: %v", err))
	}

	root, err := os.OpenRoot(exportRoot)
	if err != nil {
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to open confined export root: %v", err))
	}
	defer func() { _ = root.Close() }()

	// Ensure parent subdirectories exist inside the confined root (no symlink escape).
	if dir := path.Dir(cleanRel); dir != "." && dir != "" {
		if err := mkdirAllConfined(root, dir); err != nil {
			return "", errs.InvalidArgument("output_path", fmt.Sprintf("unable to create confined subdirectory: %v", err))
		}
	}

	tmpName := cleanRel + ".tmp-" + randomHex(8)
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", errs.InvalidArgument("output_path", fmt.Sprintf("unable to open confined output file: %v", err))
	}
	if _, wErr := f.Write(pdfBytes); wErr != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to write PDF output: %v", wErr))
	}
	if cErr := f.Close(); cErr != nil {
		_ = root.Remove(tmpName)
		return "", errs.New(errs.CodeInternal, fmt.Sprintf("unable to close PDF output: %v", cErr))
	}

	if rErr := root.Rename(tmpName, cleanRel); rErr != nil {
		_ = root.Remove(tmpName)
		return "", errs.InvalidArgument("output_path", fmt.Sprintf("unable to finalize confined PDF output: %v", rErr))
	}

	return filepath.Join(exportRoot, filepath.FromSlash(cleanRel)), nil
}

func validateConfinedPDFRelPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errs.InvalidArgument("output_path", "output_path must not be empty")
	}
	if strings.ContainsRune(s, '\x00') {
		return "", errs.InvalidArgument("output_path", "output_path contains invalid NUL byte")
	}
	// Reject Windows drive letters or leading slashes/backslashes.
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || filepath.IsAbs(s) {
		return "", errs.InvalidArgument("output_path", "output_path must be a relative path inside the export directory")
	}
	if len(s) >= 2 && s[1] == ':' {
		return "", errs.InvalidArgument("output_path", "output_path must not contain a drive letter")
	}

	slashPath := strings.ReplaceAll(s, "\\", "/")
	for seg := range strings.SplitSeq(slashPath, "/") {
		if seg == ".." {
			return "", errs.InvalidArgument("output_path", "output_path must not contain '..' traversal")
		}
	}

	clean := path.Clean(slashPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", errs.InvalidArgument("output_path", "output_path must stay inside the export directory")
	}
	if !strings.EqualFold(path.Ext(clean), ".pdf") {
		return "", errs.InvalidArgument("output_path", "output_path must end with .pdf")
	}
	return clean, nil
}

func mkdirAllConfined(root *os.Root, relDir string) error {
	parts := strings.Split(relDir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur = cur + "/" + p
		}
		if err := root.Mkdir(cur, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
