package secrets

import "os"

// checkKEKFileSecurity relies on Windows ACLs; POSIX mode bits and UIDs do not apply.
func checkKEKFileSecurity(_ os.FileInfo) error {
	return nil
}
