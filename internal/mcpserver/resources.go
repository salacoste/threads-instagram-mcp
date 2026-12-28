package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
)

const (
	// AccountsResourceURI is the static MCP resource URI for connected accounts.
	AccountsResourceURI = accounts.AccountsResourceURI
	// OperationResourceURITemplate is the MCP resource template URI for operations.
	OperationResourceURITemplate = "threads-instagram-mcp://operations/{id}"
	operationResourceURIPrefix   = "threads-instagram-mcp://operations/"
	// QuotaResourceURI is the static MCP resource URI for the default account's quota report.
	QuotaResourceURI = "threads-instagram-mcp://quota"
	// QuotaAccountResourceURITemplate is the MCP resource template URI for per-account quota reports.
	QuotaAccountResourceURITemplate = "threads-instagram-mcp://quota/{account}"
	quotaResourceURIPrefix          = "threads-instagram-mcp://quota/"
	// InboxResourceURI is the static MCP resource URI for persisted webhook inbox items.
	InboxResourceURI = inbox.ResourceURI
)

func (s *Server) registerResources() {
	if s.opts.Accounts != nil {
		s.sdk.AddResource(&mcp.Resource{
			URI:         AccountsResourceURI,
			Name:        "accounts",
			Title:       "Connected Accounts",
			Description: "Connected Meta Threads accounts for the current principal (no secrets).",
			MIMEType:    "application/json",
		}, s.handleAccountsResource)
	}

	if s.opts.Ops != nil {
		s.sdk.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: OperationResourceURITemplate,
			Name:        "operation",
			Title:       "Operation Status",
			Description: "State and chronological lifecycle events of one operation owned by the current principal.",
			MIMEType:    "application/json",
		}, s.handleOperationResource)
	}

	if s.opts.Accounts != nil && (s.opts.Guard != nil || s.opts.Quota != nil) {
		s.sdk.AddResource(&mcp.Resource{
			URI:         QuotaResourceURI,
			Name:        "quota",
			Title:       "Account Quota & Breaker",
			Description: "Stored rolling 24-hour quota usage, Meta snapshot, write breaker state, and keyword search count for the default account.",
			MIMEType:    "application/json",
		}, s.handleQuotaResource)

		s.sdk.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: QuotaAccountResourceURITemplate,
			Name:        "quota_account",
			Title:       "Account Quota & Breaker (by account)",
			Description: "Stored rolling 24-hour quota usage, Meta snapshot, write breaker state, and keyword search count for a specific account.",
			MIMEType:    "application/json",
		}, s.handleQuotaAccountResource)
	}

	if s.opts.DB != nil {
		s.sdk.AddResource(&mcp.Resource{
			URI:         InboxResourceURI,
			Name:        "inbox",
			Title:       "Webhook Inbox",
			Description: "Persisted webhook inbox items (replies, mentions, publish, delete) for the current principal. Free text is marked untrusted.",
			MIMEType:    "application/json",
		}, s.handleInboxResource)
	}
}

func (s *Server) handleAccountsResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	principal := s.resolvePrincipal(ctx)
	out, err := s.buildAccountsList(ctx, principal)
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	uri := AccountsResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}

func (s *Server) handleOperationResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if s.opts.Ops == nil {
		return nil, errs.New(errs.CodeUnavailable, "operations service is not configured")
	}
	if req == nil || req.Params == nil {
		return nil, mcp.ResourceNotFoundError("")
	}
	uri := req.Params.URI
	if !strings.HasPrefix(uri, operationResourceURIPrefix) {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	opID := strings.TrimPrefix(uri, operationResourceURIPrefix)
	if opID == "" || strings.Contains(opID, "/") {
		return nil, mcp.ResourceNotFoundError(uri)
	}

	principal := s.resolvePrincipal(ctx)
	view, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, err
	}
	b, err := json.Marshal(view)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}

func (s *Server) handleQuotaResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := QuotaResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	return s.readQuotaResource(ctx, uri, "")
}

func (s *Server) handleQuotaAccountResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if req == nil || req.Params == nil {
		return nil, mcp.ResourceNotFoundError("")
	}
	uri := req.Params.URI
	if !strings.HasPrefix(uri, quotaResourceURIPrefix) {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	accountArg := strings.TrimPrefix(uri, quotaResourceURIPrefix)
	if accountArg == "" || strings.Contains(accountArg, "/") {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	return s.readQuotaResource(ctx, uri, accountArg)
}

func (s *Server) readQuotaResource(ctx context.Context, uri, accountArg string) (*mcp.ReadResourceResult, error) {
	if s.opts.Accounts == nil || (s.opts.Guard == nil && s.opts.Quota == nil) {
		return nil, errs.New(errs.CodeUnavailable, "quota services are not configured")
	}
	principal := s.resolvePrincipal(ctx)
	ref, err := s.opts.Accounts.Resolve(ctx, principal, accountArg)
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, err
	}

	var payload any
	if ref.Platform == accounts.PlatformInstagram {
		payload, err = s.buildIGQuotaOutput(ctx, principal, ref.ID)
	} else {
		payload, err = s.buildQuotaOutput(ctx, principal, ref.ID)
	}
	if err != nil {
		if e, ok := errs.As(err); ok && e.Code == errs.CodeNotFound {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		return nil, err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}

func (s *Server) handleInboxResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := InboxResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	principal := s.resolvePrincipal(ctx)
	out, err := s.buildInboxList(ctx, inbox.Query{
		PrincipalID: principal,
		Limit:       inbox.DefaultLimit,
	})
	if err != nil {
		return nil, err
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     string(b),
			},
		},
	}, nil
}

// NotifyResourceUpdated notifies subscribed MCP clients that uri has changed.
func (s *Server) NotifyResourceUpdated(ctx context.Context, uri string) {
	s.notifyResourceUpdated(ctx, uri)
}

func (s *Server) notifyResourceUpdated(ctx context.Context, uri string) {
	if s.sdk == nil || uri == "" {
		return
	}
	_ = s.sdk.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{
		URI: uri,
	})
}
