// Package mcptest shares client-side helpers for MCP notification tests.
package mcptest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Subscribe waits for the server to register a new resource subscription before
// the test mutates the resource. Each test uses a fresh client and session.
func Subscribe(ctx context.Context, client *mcp.Client, cs *mcp.ClientSession, uri string) error {
	params := &mcp.SubscribeParams{URI: uri}
	if cs.InitializeResult().ProtocolVersion < "2026-07-28" {
		return cs.Subscribe(ctx, params) // Legacy resources/subscribe is synchronous.
	}

	// Modern Subscribe starts subscriptions/listen asynchronously. Connect can
	// also open a list-changed stream, so only accept an ack covering this URI.
	ready := make(chan struct{})
	acknowledge := sync.OnceFunc(func() { close(ready) })
	client.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			ack, ok := req.(*mcp.ClientRequest[*mcp.SubscriptionsAcknowledgedParams])
			if method == "notifications/subscriptions/acknowledged" && ok && ack.Session == cs &&
				ack.Params != nil && slices.Contains(ack.Params.Notifications.ResourceSubscriptions, uri) {
				acknowledge()
			}
			return next(ctx, method, req)
		}
	})
	if err := cs.Subscribe(ctx, params); err != nil {
		return err
	}
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for subscription acknowledgement for %q: %w", uri, ctx.Err())
	}
}
