package transport_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/transport"
)

const (
	bodyToolsList           = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
	bodyToolsListModernMeta = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`
	bodyInitialize          = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"spec","version":"0"}}}`
)

// T-01-11-1
// FR-002 AC2
func TestRouteEra_Table(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		headers map[string]string
		body    string
		want    transport.Route
	}{
		{
			name:    "modern-header-no-session",
			method:  http.MethodPost,
			headers: map[string]string{"Mcp-Protocol-Version": "2026-07-28"},
			body:    bodyToolsList,
			want:    transport.Stateless{},
		},
		{
			name:   "modern-meta-no-header",
			method: http.MethodPost,
			body:   bodyToolsListModernMeta,
			want:   transport.Stateless{},
		},
		{
			name:   "initialize",
			method: http.MethodPost,
			body:   bodyInitialize,
			want:   transport.Stateful{},
		},
		{
			name:   "session-with-modern-header",
			method: http.MethodPost,
			headers: map[string]string{
				"Mcp-Session-Id":       "sess-1",
				"Mcp-Protocol-Version": "2026-07-28",
			},
			body: bodyToolsList,
			want: transport.Stateful{},
		},
		{
			name:   "session-with-modern-meta",
			method: http.MethodPost,
			headers: map[string]string{
				"Mcp-Session-Id": "sess-1",
			},
			body: bodyToolsListModernMeta,
			want: transport.Stateful{},
		},
		{
			name:    "legacy-header-no-session",
			method:  http.MethodPost,
			headers: map[string]string{"Mcp-Protocol-Version": "2025-11-25"},
			body:    bodyToolsList,
			want:    transport.Stateful{},
		},
		{
			name:   "no-header-no-session-plain-call",
			method: http.MethodPost,
			body:   bodyToolsList,
			want:   transport.Stateful{},
		},
		{
			name:   "get-with-session",
			method: http.MethodGet,
			headers: map[string]string{
				"Mcp-Session-Id": "sess-1",
				"Accept":         "text/event-stream",
			},
			want: transport.Stateful{},
		},
		{
			name:   "delete-with-session",
			method: http.MethodDelete,
			headers: map[string]string{
				"Mcp-Session-Id": "sess-1",
			},
			want: transport.Stateful{},
		},
		{
			name:    "unsupported-version",
			method:  http.MethodPost,
			headers: map[string]string{"Mcp-Protocol-Version": "2020-01-01"},
			body:    bodyToolsList,
			want:    transport.Reject{Status: http.StatusBadRequest, Reason: "unsupported protocol version"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/mcp", strings.NewReader(tc.body))
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			got := transport.RouteEra(r, []byte(tc.body))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("RouteEra() = %#v, want %#v", got, tc.want)
			}
		})
	}
}
