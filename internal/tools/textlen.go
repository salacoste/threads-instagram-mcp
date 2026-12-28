package tools

import "github.com/rivo/uniseg"

// TextLen returns the character length of s under the single frozen text-length
// policy for Threads posts (OQ-05: Unicode extended grapheme clusters).
// Every post-text length check in package tools MUST call TextLen.
func TextLen(s string) int {
	return uniseg.GraphemeClusterCount(s)
}
