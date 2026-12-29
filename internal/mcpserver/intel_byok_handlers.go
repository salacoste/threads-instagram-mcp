package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// IntelBYOKDeps supplies optional Wave-12 (v1.6.0) dependencies for Gate 12 hub
// wiring of ToolsetIntelBYOK without modifying Server.Options in this track.
type IntelBYOKDeps struct {
	Provider intel.EnrichmentProvider
}

// IntelBYOKHandlers returns the Wave-12 EPIC-36 BYOK enrichment handler bindings
// for Gate 12 registration (registered only when BYOK double opt-in is active).
func (s *Server) IntelBYOKHandlers(deps IntelBYOKDeps) map[string]Handler {
	h := &intelBYOKHandlerSet{srv: s, deps: deps}
	return map[string]Handler{
		"intel_byok_enrich": h.handleBYOKEnrich,
	}
}

type intelBYOKHandlerSet struct {
	srv  *Server
	deps IntelBYOKDeps
}

type intelBYOKEnrichOutput struct {
	Operation        string                   `json:"operation"`
	Platform         string                   `json:"platform"`
	Provider         string                   `json:"provider"`
	Source           string                   `json:"source"`
	ComplianceNotice string                   `json:"compliance_notice"`
	Profile          *intel.EnrichedProfile   `json:"profile,omitempty"`
	PostsPage        *intel.EnrichedPostsPage `json:"posts_page,omitempty"`
	SnapshotSaved    bool                     `json:"snapshot_saved,omitempty"`
	SnapshotID       string                   `json:"snapshot_id,omitempty"`
}

func (h *intelBYOKHandlerSet) handleBYOKEnrich(ctx context.Context, call Call) (Reply, error) {
	if h.deps.Provider == nil {
		return nil, errs.New(
			errs.CodePolicyViolation,
			"BYOK external enrichment provider is not configured",
			errs.WithHint("Enable with --enable-intel-byok, --intel-byok-ack, --enrichment-provider-url, and --enrichment-provider-allow-hosts."),
		)
	}

	args, err := tools.ParseIntelBYOKEnrichArgs(call.Args)
	if err != nil {
		return nil, err
	}
	principal := h.srv.principalForDraftCall(ctx)

	out := intelBYOKEnrichOutput{
		Operation:        args.Operation,
		Platform:         args.Platform,
		Provider:         h.deps.Provider.Name(),
		Source:           intel.SourceBYOKEnrichment,
		ComplianceNotice: intel.BYOKComplianceNotice,
	}

	var (
		b       strings.Builder
		profPtr *intel.EnrichedProfile
		posts   []intel.EnrichedPost
	)

	switch args.Operation {
	case "profile_lookup":
		prof, perr := h.deps.Provider.LookupProfile(ctx, principal, args.Platform, args.Handle)
		if perr != nil {
			return nil, perr
		}
		// Enforce mandatory untrusted source and compliance metadata defensively.
		prof.Source = intel.SourceBYOKEnrichment
		prof.ComplianceNotice = intel.BYOKComplianceNotice
		prof.Untrusted.Untrusted = true
		prof.Untrusted.Source = intel.SourceBYOKEnrichment
		if prof.Untrusted.Notice == "" {
			prof.Untrusted.Notice = intel.BYOKUntrustedNotice
		}
		profPtr = &prof
		out.Profile = profPtr

		_, _ = fmt.Fprintf(&b, "BYOK Profile Lookup (%s @%s, provider=%s):\nfollowers=%d follows=%d media=%d",
			prof.Platform, prof.Handle, out.Provider, prof.FollowersCount, prof.FollowsCount, prof.MediaCount)
		if prof.Untrusted.Name != "" {
			_, _ = fmt.Fprintf(&b, "\nname: %s", wrapUntrustedText(prof.Untrusted.Name))
		}
		if prof.Untrusted.Biography != "" {
			_, _ = fmt.Fprintf(&b, "\nbiography: %s", wrapUntrustedText(prof.Untrusted.Biography))
		}
		if prof.Untrusted.Website != "" {
			_, _ = fmt.Fprintf(&b, "\nwebsite: %s", wrapUntrustedText(prof.Untrusted.Website))
		}

	case "recent_posts":
		page, perr := h.deps.Provider.ListRecentPosts(ctx, principal, args.Platform, args.Handle, args.Limit, args.Cursor)
		if perr != nil {
			return nil, perr
		}
		normalizeBYOKPostsPage(&page)
		out.PostsPage = &page
		posts = page.Posts

		_, _ = fmt.Fprintf(&b, "BYOK Recent Posts (%s @%s, provider=%s, count=%d):",
			page.Platform, page.Handle, out.Provider, len(page.Posts))
		appendBYOKPostsSummary(&b, page)

	case "topic_search":
		page, perr := h.deps.Provider.SearchTopic(ctx, principal, args.Platform, args.Query, args.Limit, args.Cursor)
		if perr != nil {
			return nil, perr
		}
		normalizeBYOKPostsPage(&page)
		out.PostsPage = &page
		posts = page.Posts

		_, _ = fmt.Fprintf(&b, "BYOK Topic Search (%s %q, provider=%s, count=%d):",
			page.Platform, page.Query, out.Provider, len(page.Posts))
		appendBYOKPostsSummary(&b, page)

	default:
		return nil, errs.InvalidArgument("operation", "unsupported BYOK operation")
	}

	if args.SaveSnapshotWatchlistID != "" {
		st, serr := h.srv.intelStore()
		if serr != nil {
			return nil, serr
		}
		snap, ierr := st.InsertBYOKSnapshot(ctx, principal, args.SaveSnapshotWatchlistID, profPtr, posts)
		if ierr != nil {
			return nil, ierr
		}
		out.SnapshotSaved = true
		out.SnapshotID = snap.ID
		_, _ = fmt.Fprintf(&b, "\nsnapshot_saved: id=%s watchlist_id=%s source=%s", snap.ID, args.SaveSnapshotWatchlistID, intel.SourceBYOKEnrichment)
	}

	_, _ = fmt.Fprintf(&b, "\nNotice: %s", out.ComplianceNotice)

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

func normalizeBYOKPostsPage(page *intel.EnrichedPostsPage) {
	if page == nil {
		return
	}
	page.Source = intel.SourceBYOKEnrichment
	page.ComplianceNotice = intel.BYOKComplianceNotice
	if page.Posts == nil {
		page.Posts = []intel.EnrichedPost{}
	}
	for i := range page.Posts {
		page.Posts[i].Source = intel.SourceBYOKEnrichment
		page.Posts[i].Untrusted.Untrusted = true
		page.Posts[i].Untrusted.Source = intel.SourceBYOKEnrichment
		if page.Posts[i].Untrusted.Notice == "" {
			page.Posts[i].Untrusted.Notice = intel.BYOKUntrustedNotice
		}
	}
}

func appendBYOKPostsSummary(b *strings.Builder, page intel.EnrichedPostsPage) {
	for _, p := range page.Posts {
		_, _ = fmt.Fprintf(b, "\n- id=%s type=%s", p.ID, p.MediaType)
		if p.Untrusted.AuthorUsername != "" {
			_, _ = fmt.Fprintf(b, " author=%s", wrapUntrustedText(p.Untrusted.AuthorUsername))
		}
		if p.Untrusted.Caption != "" {
			_, _ = fmt.Fprintf(b, " caption=%s", wrapUntrustedText(p.Untrusted.Caption))
		}
	}
	if page.NextCursor != "" {
		_, _ = fmt.Fprintf(b, "\nnext_cursor=%s", page.NextCursor)
	}
}
