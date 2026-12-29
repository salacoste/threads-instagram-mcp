package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/obs"
)

const (
	maxLiveIGMediaPerAccount    = 15
	maxLiveIGCommentPageSize    = 50
	maxCommentFetchConcurrency  = 4
)

type inboxListArgs struct {
	Account               string `json:"account"`
	Platform              string `json:"platform"`
	Kind                  string `json:"kind"`
	Since                 string `json:"since"`
	Limit                 *int   `json:"limit"`
	Cursor                string `json:"cursor"`
	UnansweredOnly        bool   `json:"unanswered_only"`
	IncludeHandled        *bool  `json:"include_handled"`
	IncludeLiveIGComments bool   `json:"include_live_ig_comments"`
	Format                string `json:"format"`
}

type inboxItemUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Text      string `json:"text,omitempty"`
	Username  string `json:"username,omitempty"`
}

type inboxItemView struct {
	ID         string             `json:"id"`
	Account    string             `json:"account"`
	Platform   string             `json:"platform,omitempty"`
	Kind       string             `json:"kind"`
	RefID      string             `json:"ref_id"`
	At         string             `json:"at"`
	Handled    *bool              `json:"handled,omitempty"`
	ViaWebhook *bool              `json:"via_webhook,omitempty"`
	Unanswered *bool              `json:"unanswered,omitempty"`
	Untrusted  inboxItemUntrusted `json:"untrusted"`
}

type inboxListOutput struct {
	Items      []inboxItemView `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

type inboxMarkHandledArgs struct {
	ItemIDs []string `json:"item_ids"`
	Handled *bool    `json:"handled"`
}

type inboxMarkHandledOutput struct {
	Updated int      `json:"updated"`
	Handled bool     `json:"handled"`
	ItemIDs []string `json:"item_ids"`
}

func boolPtr(v bool) *bool {
	b := v
	return &b
}

func (s *Server) handleInboxList(ctx context.Context, call Call) (Reply, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}
	var args inboxListArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}

	principal := callMetaFrom(ctx).principal

	platform := strings.ToLower(strings.TrimSpace(args.Platform))
	switch platform {
	case "", "all", "threads", "instagram":
	default:
		return nil, errs.InvalidArgument("platform", fmt.Sprintf("unsupported platform %q", args.Platform))
	}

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

	unifiedMode := strings.TrimSpace(args.Platform) != "" ||
		args.UnansweredOnly ||
		args.IncludeHandled != nil ||
		args.IncludeLiveIGComments

	q := inbox.Query{
		PrincipalID:    principal,
		AccountID:      accountID,
		Platform:       platform,
		Kind:           kind,
		Since:          since,
		Limit:          limit,
		Cursor:         args.Cursor,
		IncludeHandled: args.IncludeHandled,
	}

	var out inboxListOutput
	if args.IncludeLiveIGComments && platform != "threads" && (kind == "" || kind == inbox.KindReply || kind == inbox.KindMention) {
		out, err = s.buildUnifiedInboxList(ctx, q, args.UnansweredOnly)
	} else {
		out, err = s.buildInboxListWithMode(ctx, q, unifiedMode)
	}
	if err != nil {
		return nil, err
	}

	text := formatInboxText(out.Items, out.NextCursor)
	if format == string(FormatCompact) {
		text = FormatCompactInbox(out.Items, out.NextCursor)
	}
	return Result{
		Text:       text,
		Structured: out,
	}, nil
}

func (s *Server) buildInboxList(ctx context.Context, q inbox.Query) (inboxListOutput, error) {
	return s.buildInboxListWithMode(ctx, q, false)
}

func (s *Server) buildInboxListWithMode(ctx context.Context, q inbox.Query, unifiedMode bool) (inboxListOutput, error) {
	if s.opts.DB == nil {
		return inboxListOutput{}, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}
	page, err := inbox.List(ctx, s.opts.DB, q)
	if err != nil {
		return inboxListOutput{}, err
	}

	return toInboxListOutput(page.Items, page.NextCursor, unifiedMode), nil
}

func toInboxListOutput(items []inbox.Item, nextCursor string, unifiedMode bool) inboxListOutput {
	views := make([]inboxItemView, 0, len(items))
	for _, it := range items {
		ts := ""
		if !it.At.IsZero() {
			ts = it.At.UTC().Format(time.RFC3339)
		}
		v := inboxItemView{
			ID:      it.ID,
			Account: it.AccountID,
			Kind:    string(it.Kind),
			RefID:   it.RefID,
			At:      ts,
			Untrusted: inboxItemUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Text:      it.Text,
				Username:  it.Username,
			},
		}
		if unifiedMode {
			v.Platform = it.Platform
			v.Handled = boolPtr(it.Handled)
			v.ViaWebhook = boolPtr(it.ViaWebhook)
			v.Unanswered = it.Unanswered
		}
		views = append(views, v)
	}
	return inboxListOutput{
		Items:      views,
		NextCursor: nextCursor,
	}
}

func (s *Server) buildUnifiedInboxList(ctx context.Context, q inbox.Query, unansweredOnly bool) (inboxListOutput, error) {
	if s.opts.DB == nil {
		return inboxListOutput{}, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}

	var (
		hasCursor bool
		cursorAt  time.Time
		cursorID  string
	)
	if q.Cursor != "" {
		var err error
		cursorAt, cursorID, err = inbox.DecodeCursor(q.Cursor)
		if err != nil {
			return inboxListOutput{}, err
		}
		hasCursor = true
	}

	limit := q.Limit
	if limit <= 0 {
		limit = inbox.DefaultLimit
	}

	// Query persisted webhook items without IncludeHandled filtering first so handled
	// webhook rows still deduplicate against live IG comments.
	dbPage, err := inbox.List(ctx, s.opts.DB, inbox.Query{
		PrincipalID: q.PrincipalID,
		AccountID:   q.AccountID,
		Platform:    q.Platform,
		Kind:        q.Kind,
		Since:       q.Since,
		Limit:       inbox.MaxLimit,
		Cursor:      q.Cursor,
	})
	if err != nil {
		return inboxListOutput{}, err
	}

	merged := make([]inbox.Item, 0, len(dbPage.Items))
	persistedByAcctRef := make(map[string]int, len(dbPage.Items))
	for _, it := range dbPage.Items {
		idx := len(merged)
		merged = append(merged, it)
		if it.RefID != "" {
			key := it.AccountID + ":" + it.RefID
			if _, exists := persistedByAcctRef[key]; !exists {
				persistedByAcctRef[key] = idx
			}
		}
	}

	igAccounts, err := s.resolveActiveIGAccounts(ctx, q.PrincipalID, q.AccountID)
	if err != nil {
		return inboxListOutput{}, err
	}

	if len(igAccounts) > 0 {
		handledIDs, err := inbox.AllHandledIDs(ctx, s.opts.DB, q.PrincipalID)
		if err != nil {
			return inboxListOutput{}, err
		}
		singleTarget := q.AccountID != "" || len(igAccounts) == 1
		for _, acct := range igAccounts {
			liveItems, err := s.fetchLiveIGInboxItems(ctx, acct, q.Kind, q.Since, handledIDs, merged, persistedByAcctRef)
			if err != nil {
				if singleTarget {
					return inboxListOutput{}, err
				}
				continue
			}
			merged = append(merged, liveItems...)
		}
	}

	filtered := make([]inbox.Item, 0, len(merged))
	for _, it := range merged {
		if q.IncludeHandled != nil && !*q.IncludeHandled && it.Handled {
			continue
		}
		if unansweredOnly && it.Unanswered != nil && !*it.Unanswered {
			continue
		}
		if hasCursor && !afterInboxCursor(it.At, it.ID, cursorAt, cursorID) {
			continue
		}
		filtered = append(filtered, it)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if !filtered[i].At.Equal(filtered[j].At) {
			return filtered[i].At.After(filtered[j].At)
		}
		return filtered[i].ID > filtered[j].ID
	})

	var nextCursor string
	if len(filtered) > limit {
		filtered = filtered[:limit]
		last := filtered[len(filtered)-1]
		cur, err := inbox.EncodeCursor(last.At, last.ID)
		if err != nil {
			return inboxListOutput{}, err
		}
		nextCursor = cur
	}

	return toInboxListOutput(filtered, nextCursor, true), nil
}

func afterInboxCursor(at time.Time, id string, cursorAt time.Time, cursorID string) bool {
	if at.Before(cursorAt) {
		return true
	}
	if at.Equal(cursorAt) && id < cursorID {
		return true
	}
	return false
}

func (s *Server) resolveActiveIGAccounts(ctx context.Context, principal, accountID string) ([]accounts.Account, error) {
	if s.opts.Accounts == nil {
		return nil, nil
	}
	if accountID != "" {
		acct, err := s.opts.Accounts.Get(ctx, principal, accountID)
		if err != nil {
			return nil, err
		}
		if acct.Platform != accounts.PlatformInstagram || acct.Status != accounts.StatusActive {
			return nil, nil
		}
		return []accounts.Account{acct}, nil
	}
	accts, err := s.opts.Accounts.List(ctx, principal)
	if err != nil {
		return nil, err
	}
	igAccts := make([]accounts.Account, 0, len(accts))
	for _, a := range accts {
		if a.Platform == accounts.PlatformInstagram && a.Status == accounts.StatusActive {
			igAccts = append(igAccts, a)
		}
	}
	return igAccts, nil
}

type liveCommentEntry struct {
	comment    instagram.Comment
	unanswered bool
}

func (s *Server) fetchLiveIGInboxItems(
	ctx context.Context,
	acct accounts.Account,
	kind inbox.Kind,
	since time.Time,
	handledIDs map[string]bool,
	merged []inbox.Item,
	persistedByAcctRef map[string]int,
) ([]inbox.Item, error) {
	if s.opts.Accounts == nil {
		return []inbox.Item{}, nil
	}
	client, _, err := s.opts.Accounts.IGClient(ctx, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	reg := obs.DefaultRegistry()
	var added []inbox.Item

	if kind == "" || kind == inbox.KindReply {
		mediaPage, err := client.ListMedia(ctx, maxLiveIGMediaPerAccount, "")
		if err != nil {
			return nil, s.handleIGCallError(ctx, acct, err)
		}
		mediaItems := mediaPage.Items
		if len(mediaItems) > maxLiveIGMediaPerAccount {
			mediaItems = mediaItems[:maxLiveIGMediaPerAccount]
		}

		type mediaCommentsResult struct {
			entries []liveCommentEntry
			err     error
		}
		results := make([]mediaCommentsResult, len(mediaItems))
		sem := make(chan struct{}, maxCommentFetchConcurrency)
		var wg sync.WaitGroup
		for idx, m := range mediaItems {
			wg.Add(1)
			go func(i int, mediaID string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					results[i] = mediaCommentsResult{err: ctx.Err()}
					return
				}
				defer func() { <-sem }()

				cmPage, cErr := client.ListComments(ctx, mediaID, maxLiveIGCommentPageSize, "")
				if cErr != nil {
					results[i] = mediaCommentsResult{err: cErr}
					return
				}
				entries := make([]liveCommentEntry, 0, len(cmPage.Items))
				for _, cm := range cmPage.Items {
					unanswered := cm.ReplyCount == 0
					if cm.ReplyCount > 0 && strings.TrimSpace(acct.Handle) != "" {
						replies, rErr := client.ListReplies(ctx, cm.ID)
						if rErr == nil {
							unanswered = !hasIGReplyByHandle(replies, acct.Handle)
						}
					}
					entries = append(entries, liveCommentEntry{
						comment:    cm,
						unanswered: unanswered,
					})
				}
				results[i] = mediaCommentsResult{entries: entries}
			}(idx, m.ID)
		}
		wg.Wait()

		var (
			errCount int
			firstErr error
		)
		for _, res := range results {
			if res.err != nil {
				errCount++
				if firstErr == nil {
					firstErr = res.err
				}
				continue
			}
			for _, entry := range res.entries {
				cm := entry.comment
				if !since.IsZero() && !cm.Timestamp.IsZero() && cm.Timestamp.Before(since) {
					continue
				}
				key := acct.ID + ":" + cm.ID
				if idx, ok := persistedByAcctRef[key]; ok {
					if merged != nil && idx >= 0 && idx < len(merged) {
						unanswered := entry.unanswered
						merged[idx].ViaWebhook = true
						merged[idx].Unanswered = &unanswered
					}
					continue
				}
				liveID := "ig_comment:" + cm.ID
				unanswered := entry.unanswered
				persistedByAcctRef[key] = -1
				added = append(added, inbox.Item{
					ID:         liveID,
					AccountID:  acct.ID,
					Platform:   accounts.PlatformInstagram,
					Kind:       inbox.KindReply,
					RefID:      cm.ID,
					At:         cm.Timestamp.UTC(),
					Text:       reg.RedactString(cm.Text),
					Username:   reg.RedactString(cm.Username),
					Handled:    handledIDs[liveID],
					ViaWebhook: false,
					Unanswered: &unanswered,
				})
			}
		}
		if len(mediaItems) > 0 && errCount == len(mediaItems) && firstErr != nil {
			return nil, s.handleIGCallError(ctx, acct, firstErr)
		}
	}

	// Optional /tags enrichment for tagged media mentions.
	if kind == "" || kind == inbox.KindMention {
		if dc, ok := client.(instagram.DiscoveryClient); ok {
			tagsPage, tErr := dc.ListTags(ctx, acct.MetaUserID, maxLiveIGMediaPerAccount, "")
			if tErr == nil {
				for _, tm := range tagsPage.Items {
					if !since.IsZero() && !tm.Timestamp.IsZero() && tm.Timestamp.Before(since) {
						continue
					}
					key := acct.ID + ":" + tm.ID
					if _, exists := persistedByAcctRef[key]; exists {
						continue
					}
					tagID := "ig_tag:" + acct.ID + ":" + tm.ID
					persistedByAcctRef[key] = -1
					added = append(added, inbox.Item{
						ID:         tagID,
						AccountID:  acct.ID,
						Platform:   accounts.PlatformInstagram,
						Kind:       inbox.KindMention,
						RefID:      tm.ID,
						At:         tm.Timestamp.UTC(),
						Text:       reg.RedactString(tm.Caption),
						Username:   reg.RedactString(tm.Username),
						Handled:    handledIDs[tagID],
						ViaWebhook: false,
					})
				}
			}
		}
	}

	return added, nil
}

func hasIGReplyByHandle(replies []instagram.Comment, handle string) bool {
	target := strings.TrimPrefix(strings.TrimSpace(handle), "@")
	if target == "" {
		return false
	}
	for _, r := range replies {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(r.Username), "@"), target) {
			return true
		}
	}
	return false
}

func (s *Server) handleInboxMarkHandled(ctx context.Context, call Call) (Reply, error) {
	if s.opts.DB == nil {
		return nil, errs.New(errs.CodeUnavailable, "inbox store is not configured")
	}
	var args inboxMarkHandledArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	handled := true
	if args.Handled != nil {
		handled = *args.Handled
	}

	principal := callMetaFrom(ctx).principal
	normalizedIDs, err := inbox.NormalizeItemIDs(args.ItemIDs)
	if err != nil {
		return nil, err
	}
	updated, err := inbox.MarkHandled(ctx, s.opts.DB, principal, normalizedIDs, handled)
	if err != nil {
		return nil, err
	}

	out := inboxMarkHandledOutput{
		Updated: updated,
		Handled: handled,
		ItemIDs: normalizedIDs,
	}
	stateLabel := "handled"
	if !handled {
		stateLabel = "unhandled"
	}
	return Result{
		Text:       fmt.Sprintf("Marked %d inbox item(s) as %s.", updated, stateLabel),
		Structured: out,
	}, nil
}

func formatInboxText(items []inboxItemView, nextCursor string) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Inbox items (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s account=%s", it.ID, it.Account)
		if it.Platform != "" {
			_, _ = fmt.Fprintf(&b, " platform=%s", it.Platform)
		}
		_, _ = fmt.Fprintf(&b, " kind=%s ref_id=%s at=%s", it.Kind, it.RefID, it.At)
		if it.Handled != nil {
			_, _ = fmt.Fprintf(&b, " handled=%t", *it.Handled)
		}
		if it.ViaWebhook != nil {
			_, _ = fmt.Fprintf(&b, " via_webhook=%t", *it.ViaWebhook)
		}
		if it.Unanswered != nil {
			_, _ = fmt.Fprintf(&b, " unanswered=%t", *it.Unanswered)
		}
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
