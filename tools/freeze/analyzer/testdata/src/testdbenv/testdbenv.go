package testdbenv

import "os"

func Disallowed() string {
	return os.Getenv("THREADS_INSTAGRAM_MCP_TEST_DB") // want `frozen-analyzer: THREADS_INSTAGRAM_MCP_TEST_DB may only be read in internal/testkit`
}
