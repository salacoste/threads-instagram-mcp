package linkname

import _ "unsafe"

// want +2 `frozen-analyzer: //go:build or //go:linkname not allowlisted`
//
//go:linkname nanotime runtime.nanotime
func nanotime() int64 { return 0 }
