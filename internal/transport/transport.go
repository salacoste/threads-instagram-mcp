// Package transport serves the MCP server over stdio and HTTP, and routes the two MCP
// protocol eras on one /mcp endpoint (ADR-03). With mcpserver it is the only package that may
// import the MCP SDK.
package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
)

// Route is where RouteEra sends an HTTP request: Stateless, Stateful or Reject.
type Route interface{ isRoute() }

// Stateless goes to the stateless streamable HTTP handler (2026-07-28 clients).
type Stateless struct{}

// Stateful goes to the stateful streamable HTTP handler (2025-11-25 clients, sessions).
type Stateful struct{}

// Reject answers the request with Status and Reason without reaching a handler.
type Reject struct {
	Status int
	Reason string
}

func (Stateless) isRoute() {}
func (Stateful) isRoute()  {}
func (Reject) isRoute()    {}

type rpcProbe struct {
	Method string `json:"method"`
	Params struct {
		Meta map[string]any `json:"_meta"`
	} `json:"params"`
}

// RouteEra decides which handler serves r. body is the already read request body (it may be
// empty for GET and DELETE). It is a pure function. Rules, in order:
//  1. an Mcp-Session-Id header: Stateful;
//  2. a JSON-RPC initialize: Stateful;
//  3. an Mcp-Protocol-Version header of 2026-07-28, or a _meta protocol version of 2026-07-28
//     in the body: Stateless;
//  4. an Mcp-Protocol-Version header that is not one of the two supported eras:
//     Reject{400, "unsupported protocol version"};
//  5. anything else: Stateful (the stateful handler answers with its own session error).
func RouteEra(r *http.Request, body []byte) Route {
	// Rule 1: Mcp-Session-Id header always routes to Stateful.
	if r.Header.Get("Mcp-Session-Id") != "" {
		return Stateful{}
	}

	var probe rpcProbe
	if len(body) > 0 {
		_ = json.Unmarshal(body, &probe)
	}

	// Rule 2: JSON-RPC initialize always routes to Stateful.
	if probe.Method == "initialize" {
		return Stateful{}
	}

	// Rule 3: Mcp-Protocol-Version: 2026-07-28 or _meta protocol version 2026-07-28.
	pv := r.Header.Get("Mcp-Protocol-Version")
	if pv == mcpserver.EraModern {
		return Stateless{}
	}
	if pv == "" && hasModernMeta(probe.Params.Meta) {
		return Stateless{}
	}

	// Rule 4: unsupported Mcp-Protocol-Version header.
	if pv != "" && pv != mcpserver.EraModern && pv != mcpserver.EraLegacy {
		return Reject{
			Status: http.StatusBadRequest,
			Reason: "unsupported protocol version",
		}
	}

	// Rule 5: anything else goes to Stateful.
	return Stateful{}
}

func hasModernMeta(meta map[string]any) bool {
	if len(meta) == 0 {
		return false
	}
	if v, ok := meta["io.modelcontextprotocol/protocolVersion"].(string); ok && v == mcpserver.EraModern {
		return true
	}
	if v, ok := meta["protocolVersion"].(string); ok && v == mcpserver.EraModern {
		return true
	}
	return false
}

// HTTP is the mounted /mcp endpoint.
type HTTP struct {
	stateless *mcp.StreamableHTTPHandler
	stateful  *mcp.StreamableHTTPHandler
}

// NewHTTP mounts one /mcp on mux that dispatches by RouteEra to a stateless or a stateful
// streamable HTTP handler, both serving srv.
func NewHTTP(mux *http.ServeMux, srv *mcpserver.Server) *HTTP {
	getServer := func(*http.Request) *mcp.Server { return srv.SDK() }
	h := &HTTP{
		stateless: mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{
			Stateless: true,
		}),
		stateful: mcp.NewStreamableHTTPHandler(getServer, &mcp.StreamableHTTPOptions{
			Stateless: false,
		}),
	}
	mux.Handle("/mcp", h)
	return h
}

func (h *HTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "failed to read request body", http.StatusBadRequest)
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
	}

	switch route := RouteEra(r, body).(type) {
	case Stateless:
		h.stateless.ServeHTTP(w, r)
	case Stateful:
		h.stateful.ServeHTTP(w, r)
	case Reject:
		http.Error(w, route.Reason, route.Status)
	default:
		h.stateful.ServeHTTP(w, r)
	}
}

// ServeStdio serves srv over newline-delimited JSON-RPC on in/out until in reaches EOF or ctx
// ends. A clean end returns nil.
func ServeStdio(ctx context.Context, srv *mcpserver.Server, in io.ReadCloser, out io.WriteCloser) error {
	err := srv.SDK().Run(ctx, &mcp.IOTransport{
		Reader: in,
		Writer: out,
	})
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}
