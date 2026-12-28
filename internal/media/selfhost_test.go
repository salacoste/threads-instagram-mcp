package media

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// T-06-04-9
// FR-053 AC1
func TestSelfHost_RequiresHTTPSPublicURL(t *testing.T) {
	testkit.NoNetwork(t)

	db := testkit.NewDB(t)
	clk := testkit.FixedClock(testkit.T0)

	cases := []struct {
		name      string
		publicURL string
		wantOK    bool
	}{
		{"empty", "", false},
		{"http", "http://media.example.test", false},
		{"https", "https://media.example.test", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewSelfHost(db.DB, clk, tc.publicURL, SelfHostOptions{DataDir: t.TempDir()})
			if tc.wantOK {
				if err != nil {
					t.Fatalf("NewSelfHost(%q) = %v, want nil", tc.publicURL, err)
				}
				return
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeInvalidArgument || de.Details["field"] != "public_url" {
				t.Fatalf("NewSelfHost(%q) = %v, want invalid_argument{field=public_url}", tc.publicURL, err)
			}
		})
	}
}
