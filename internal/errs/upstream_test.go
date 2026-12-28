package errs_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const untrustedPrefix = "[untrusted] "

func normalized(msg string) *errs.UpstreamError {
	e := errs.New(errs.CodeUpstreamError, "meta failed", errs.WithUpstream(errs.UpstreamError{
		Code: 190, Subcode: 463, FBTraceID: "trace-1", Message: msg,
	}))
	return e.Upstream
}

// upstreamCases are shared by the table test and the fuzz seed corpus.
var upstreamCases = []struct {
	name string
	in   string
	want string
}{
	{"short", "boom", untrustedPrefix + "boom"},
	{"exactly-300", strings.Repeat("a", 300), untrustedPrefix + strings.Repeat("a", 300)},
	{"301-cut", strings.Repeat("a", 301), untrustedPrefix + strings.Repeat("a", 300) + "…"},
	// 301 two-byte runes: a byte-based cut at 300 would keep only 150 runes.
	{"cyrillic-boundary", strings.Repeat("я", 301), untrustedPrefix + strings.Repeat("я", 300) + "…"},
	// 299 ASCII + one 4-byte emoji + "b" = 301 runes; the emoji is rune 300 and must be kept whole.
	{"emoji-boundary", strings.Repeat("a", 299) + "😀" + "b", untrustedPrefix + strings.Repeat("a", 299) + "😀" + "…"},
	{"already-prefixed", untrustedPrefix + "boom", untrustedPrefix + "boom"},
	{"already-prefixed-long", untrustedPrefix + strings.Repeat("a", 301), untrustedPrefix + strings.Repeat("a", 300) + "…"},
	{"empty", "", untrustedPrefix},
}

// T-01-07-3
// FR-005 AC2
func TestUpstream_UntrustedPrefixAndTruncate(t *testing.T) {
	for _, tc := range upstreamCases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalized(tc.in)
			if got == nil {
				t.Fatal("Upstream is nil after WithUpstream")
			}
			if got.Message != tc.want {
				t.Fatalf("Message = %q (%d runes), want %q (%d runes)",
					got.Message, utf8.RuneCountInString(got.Message), tc.want, utf8.RuneCountInString(tc.want))
			}
			if got.Code != 190 || got.Subcode != 463 || got.FBTraceID != "trace-1" {
				t.Fatalf("other upstream fields changed: %+v", *got)
			}
		})
	}
}

// T-01-07-4
// FR-005 AC2
func FuzzUpstreamMessage(f *testing.F) {
	for _, tc := range upstreamCases {
		f.Add(tc.in)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if !utf8.ValidString(in) {
			return // the property is defined for valid UTF-8 input
		}
		got := normalized(in).Message
		if !strings.HasPrefix(got, untrustedPrefix) {
			t.Fatalf("missing prefix: %q", got)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("output is not valid UTF-8: %q", got)
		}
		rest := strings.TrimPrefix(got, untrustedPrefix)
		if n := utf8.RuneCountInString(rest); n > 301 {
			t.Fatalf("%d runes after the prefix, want at most 301 (300 + ellipsis)", n)
		}
		src := strings.TrimPrefix(in, untrustedPrefix)
		if utf8.RuneCountInString(src) <= 300 {
			if rest != src {
				t.Fatalf("short input changed: got %q, want %q", rest, src)
			}
		} else if want := string([]rune(src)[:300]) + "…"; rest != want {
			t.Fatalf("long input cut wrongly: got %q, want %q", rest, want)
		}
	})
}
