package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
)

type inboxListArgs struct {
	Account string `json:"account"`
	Kind    string `json:"kind"`
	Since   string `json:"since"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
}

type inboxItemUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Text      string `json:"text,omitempty"`
	Username  string `json:"username,omitempty"`
}

type inboxItemView struct {
	ID        string             `json:"id"`
	Account   string             `json:"account"`
	Kind      string             `json:"kind"`
	RefID     string             `json:"ref_id"`
	At        string             `json:"at"`
	Untrusted inboxItemUntrusted `json:"untrusted"`
}

type inboxListOutput struct {
	Items      []inboxItemView `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

func (s *Server) handleInboxList(ctx context.Context, call Call) (Reply, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}
	var args inboxListArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	principal := callMetaFrom(ctx).principal

	var accountID string
	if acctArg := strings.TrimSpace(args.Account); acctArg != "" {
		if s.opts.Accounts != nil {
			ref, err := s.opts.Accounts.Resolve(ctx, principal, acctArg)
			if err != nil {
				return nil, err
			}
			accountID = ref.ID
		} else {
			accountID = acctArg
		}
	}

	kind := inbox.Kind(strings.TrimSpace(args.Kind))
	if kind != "" && !inbox.ValidKind(kind) {
		return nil, errs.InvalidArgument("kind", fmt.Sprintf("unsupported inbox kind %q", args.Kind))
	}

	since, err := parseRFC3339Arg("since", args.Since)
	if err != nil {
		return nil, err
	}

	limit := inbox.DefaultLimit
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > inbox.MaxLimit {
			return nil, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", inbox.MaxLimit))
		}
		limit = *args.Limit
	}

	out, err := s.buildInboxList(ctx, inbox.Query{
		PrincipalID: principal,
		AccountID:   accountID,
		Kind:        kind,
		Since:       since,
		Limit:       limit,
		Cursor:      args.Cursor,
	})
	if err != nil {
		return nil, err
	}

	return Result{
		Text:       formatInboxText(out.Items, out.NextCursor),
		Structured: out,
	}, nil
}

func (s *Server) buildInboxList(ctx context.Context, q inbox.Query) (inboxListOutput, error) {
	if s.opts.DB == nil {
		return inboxListOutput{}, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}
	page, err := inbox.List(ctx, s.opts.DB, q)
	if err != nil {
		return inboxListOutput{}, err
	}

	items := make([]inboxItemView, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, inboxItemView{
			ID:      it.ID,
			Account: it.AccountID,
			Kind:    string(it.Kind),
			RefID:   it.RefID,
			At:      it.At.UTC().Format(time.RFC3339),
			Untrusted: inboxItemUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Text:      it.Text,
				Username:  it.Username,
			},
		})
	}
	return inboxListOutput{
		Items:      items,
		NextCursor: page.NextCursor,
	}, nil
}

func formatInboxText(items []inboxItemView, nextCursor string) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Inbox items (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s account=%s kind=%s ref_id=%s at=%s", it.ID, it.Account, it.Kind, it.RefID, it.At)
		if it.Untrusted.Username != "" {
			_, _ = fmt.Fprintf(&b, " author=%s", wrapUntrustedText(it.Untrusted.Username))
		}
		if it.Untrusted.Text != "" {
			_, _ = fmt.Fprintf(&b, " text=%s", wrapUntrustedText(it.Untrusted.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}
	return b.String()
}
