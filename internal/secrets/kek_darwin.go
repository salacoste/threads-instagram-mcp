package secrets

import (
	"os"
	"syscall"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func checkKEKFileSecurity(info os.FileInfo) error {
	if info.Mode().Perm() != 0o600 {
		return errs.New(
			errs.CodeKEKUnavailable,
			"KEK file permissions must be 0600",
			errs.WithHint("run chmod 600 on the KEK file"),
		)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		uid := os.Getuid()
		if uid < 0 || st.Uid != uint32(uid) { // #nosec G115 -- uid checked non-negative
			return errs.New(
				errs.CodeKEKUnavailable,
				"KEK file must be owned by the current user",
				errs.WithHint("change ownership to the current user and run chmod 600"),
			)
		}
	}
	return nil
}
