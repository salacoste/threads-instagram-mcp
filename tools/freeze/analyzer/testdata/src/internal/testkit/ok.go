package testkit

import "os"

func Allowed() string {
	return os.Getenv("THREADS_INSTAGRAM_MCP_TEST_DB")
}
