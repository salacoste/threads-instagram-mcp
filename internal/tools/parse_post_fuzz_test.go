package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-07-01-7
// FR-040 AC4
func FuzzParsePost(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {
		var dto tools.PostDTO
		if err := json.Unmarshal(data, &dto); err != nil {
			return
		}

		intent, err := tools.ParsePost(dto)
		if err != nil {
			e, ok := errs.As(err)
			if !ok {
				t.Fatalf("ParsePost returned non-*errs.Error: %T (%v)", err, err)
			}
			if e.Code != errs.CodeInvalidArgument {
				t.Fatalf("ParsePost error code = %q, want %q", e.Code, errs.CodeInvalidArgument)
			}
			field, _ := e.Details["field"].(string)
			if field == "" {
				t.Fatalf("ParsePost error missing non-empty details.field: %+v", e)
			}
			return
		}

		if kind := intent.Kind(); kind != domain.KindPost && kind != domain.KindQuote {
			t.Fatalf("unexpected intent kind %q", kind)
		}
		if digest, err := domain.Digest(intent); err != nil || digest == "" {
			t.Fatalf("domain.Digest failed on valid intent: digest=%q err=%v", digest, err)
		}
	})
}
