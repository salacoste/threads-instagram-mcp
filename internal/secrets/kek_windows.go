package secrets

import "os"

// Windows file metadata cannot establish Unix ownership and mode 0600.
func fileOwnerUID(os.FileInfo) (uint32, bool) {
	return 0, false
}
