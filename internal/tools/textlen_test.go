package tools_test

import (
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// textLenRule selects the active counting rule column in TestTextLen_Rule.
// OQ-05: frozen to "graphemes" pending owner live-test confirmation.
const textLenRule = "graphemes"

// T-07-01-1
// FR-040 AC2
func TestTextLen_Rule(t *testing.T) {
	cases := []struct {
		name       string
		input      string
		graphemes  int
		codepoints int
		utf16      int
	}{
		{
			name:       "empty",
			input:      "",
			graphemes:  0,
			codepoints: 0,
			utf16:      0,
		},
		{
			name:       "ascii",
			input:      "hello world",
			graphemes:  11,
			codepoints: 11,
			utf16:      11,
		},
		{
			name:       "cyrillic",
			input:      "Привет",
			graphemes:  6,
			codepoints: 6,
			utf16:      6,
		},
		{
			name:       "zwj_family_emoji",
			input:      "\U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466",
			graphemes:  1,
			codepoints: 7,
			utf16:      11,
		},
		{
			name:       "flag_sequence",
			input:      "\U0001F1FA\U0001F1F8",
			graphemes:  1,
			codepoints: 2,
			utf16:      4,
		},
		{
			name:       "combining_marks",
			input:      "e\u0301",
			graphemes:  1,
			codepoints: 2,
			utf16:      2,
		},
		{
			name:       "surrogate_pair_emoji",
			input:      "\U0001F680",
			graphemes:  1,
			codepoints: 1,
			utf16:      2,
		},
		{
			name:       "mixed_all",
			input:      "Hi Привет e\u0301 \U0001F680 \U0001F1FA\U0001F1F8 \U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466",
			graphemes:  17,
			codepoints: 25,
			utf16:      32,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if gotCP := utf8.RuneCountInString(tc.input); gotCP != tc.codepoints {
				t.Fatalf("table codepoints mismatch for %s: got %d, table has %d", tc.name, gotCP, tc.codepoints)
			}
			if gotU16 := len(utf16.Encode([]rune(tc.input))); gotU16 != tc.utf16 {
				t.Fatalf("table utf16 mismatch for %s: got %d, table has %d", tc.name, gotU16, tc.utf16)
			}

			var want int
			switch textLenRule {
			case "graphemes":
				want = tc.graphemes
			case "codepoints":
				want = tc.codepoints
			case "utf16":
				want = tc.utf16
			default:
				t.Fatalf("unknown textLenRule %q", textLenRule)
			}

			if got := tools.TextLen(tc.input); got != want {
				t.Fatalf("TextLen(%q) = %d, want %d (rule=%s)", tc.input, got, want, textLenRule)
			}
		})
	}
}
