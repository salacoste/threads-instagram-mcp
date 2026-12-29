package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/inbox"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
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
	// DraftsResourceURI is the static MCP resource URI for principal-owned local drafts.
	DraftsResourceURI = drafts.ResourceURI
	// PlatformLimitsResourceURI is the static MCP resource URI for Threads and Instagram platform limits.
	PlatformLimitsResourceURI = "threads-instagram-mcp://platform-limits"
	// MediaKitPDFResourceURITemplate is the MCP resource template URI for cached principal-scoped Media Kit PDFs.
	MediaKitPDFResourceURITemplate = "threads-instagram-mcp://media-kit/{id}.pdf"
	mediaKitPDFResourceURIPrefix   = "threads-instagram-mcp://media-kit/"
	// InspirationsResourceURI is the static MCP resource URI for principal-owned inspiration swipe-file items.
	InspirationsResourceURI = "threads-instagram-mcp://inspirations"
)

func (s *Server) registerResources() {
	s.sdk.AddResource(&mcp.Resource{
		URI:         PlatformLimitsResourceURI,
		Name:        "platform_limits",
		Title:       "Threads & Instagram Platform Limits",
		Description: "Canonical Threads and Instagram character/UTF-8 limits, rolling 24h quotas, carousel rules, hashtag budget, DM/Private Reply windows, and retired-to-replacement metrics.",
		MIMEType:    "application/json",
	}, s.handlePlatformLimitsResource)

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

		s.sdk.AddResource(&mcp.Resource{
			URI:         DraftsResourceURI,
			Name:        "drafts",
			Title:       "Local Drafts & Idea Bank",
			Description: "Local-first Threads and Instagram drafts and ideas owned by the current principal.",
			MIMEType:    "application/json",
		}, s.handleDraftsResource)

		s.sdk.AddResource(&mcp.Resource{
			URI:         InspirationsResourceURI,
			Name:        "inspirations",
			Title:       "Inspiration Swipe-File",
			Description: "Principal-scoped inspiration swipe-file items (with untrusted metadata markers).",
			MIMEType:    "application/json",
		}, s.handleInspirationsResource)
	}

	if s.opts.DB != nil || s.opts.Accounts != nil {
		s.sdk.AddResourceTemplate(&mcp.ResourceTemplate{
			URITemplate: MediaKitPDFResourceURITemplate,
			Name:        "media_kit_pdf",
			Title:       "Media Kit PDF",
			Description: "Principal-scoped rendered Media Kit PDF document (binary application/pdf).",
			MIMEType:    "application/pdf",
		}, s.handleMediaKitPDFResource)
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

func (s *Server) handleDraftsResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := DraftsResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	out, err := s.buildDraftsResource(ctx)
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

func (s *Server) handleMediaKitPDFResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	if req == nil || req.Params == nil {
		return nil, mcp.ResourceNotFoundError("")
	}
	uri := req.Params.URI
	if !strings.HasPrefix(uri, mediaKitPDFResourceURIPrefix) || !strings.HasSuffix(uri, ".pdf") {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	id := strings.TrimSuffix(strings.TrimPrefix(uri, mediaKitPDFResourceURIPrefix), ".pdf")
	if id == "" || strings.Contains(id, "/") {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	principal := s.resolvePrincipal(ctx)
	cached, ok := s.MediaKitPDFCache().Get(principal, id)
	if !ok {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/pdf",
				Blob:     cached.Bytes,
			},
		},
	}, nil
}

func (s *Server) handleInspirationsResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := InspirationsResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	st, err := s.intelStore()
	if err != nil {
		return nil, err
	}
	principal := s.resolvePrincipal(ctx)
	page, err := st.ListInspirations(ctx, intel.ListInspirationsQuery{
		PrincipalID: principal,
		Limit:       100,
	})
	if err != nil {
		return nil, err
	}
	views := make([]inspirationView, 0, len(page.Items))
	for _, it := range page.Items {
		views = append(views, toInspirationView(it))
	}
	b, err := json.Marshal(intelInspirationListOutput{
		Items:      views,
		NextCursor: page.NextCursor,
	})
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

type platformLimitsPayload struct {
	SchemaVersion  string                  `json:"schema_version"`
	Threads        threadsPlatformLimits   `json:"threads"`
	Instagram      instagramPlatformLimits `json:"instagram"`
	RetiredMetrics map[string]string       `json:"retired_metrics"`
}

type threadsPlatformLimits struct {
	TextMaxChars       int                 `json:"text_max_chars"`
	TextLimitUnit      string              `json:"text_limit_unit"`
	AltTextMaxChars    int                 `json:"alt_text_max_chars"`
	TopicTagMaxChars   int                 `json:"topic_tag_max_chars"`
	CarouselMinItems   int                 `json:"carousel_min_items"`
	CarouselMaxItems   int                 `json:"carousel_max_items"`
	ChainMaxPosts      int                 `json:"chain_max_posts"`
	DailyRollingQuotas threadsDailyQuotas  `json:"daily_rolling_quotas"`
}

type threadsDailyQuotas struct {
	PostsPer24h   int `json:"posts_per_24h"`
	RepliesPer24h int `json:"replies_per_24h"`
	DeletesPer24h int `json:"deletes_per_24h"`
}

type instagramPlatformLimits struct {
	CaptionMaxChars          int                       `json:"caption_max_chars"`
	AltTextMaxChars          int                       `json:"alt_text_max_chars"`
	DMTextMaxUTF8Bytes       int                       `json:"dm_text_max_utf8_bytes"`
	PrivateReplyMaxUTF8Bytes int                       `json:"private_reply_max_utf8_bytes"`
	CarouselMinItems         int                       `json:"carousel_min_items"`
	CarouselMaxItems         int                       `json:"carousel_max_items"`
	CarouselSupportsMixed    bool                      `json:"carousel_supports_mixed_media"`
	AspectRatios             instagramAspectRatios     `json:"aspect_ratios"`
	DailyRollingQuotas       instagramDailyQuotas      `json:"daily_rolling_quotas"`
	HashtagBudget            instagramHashtagBudget    `json:"hashtag_budget"`
	MessagingWindows         instagramMessagingWindows `json:"messaging_windows"`
	DemographicsMinFollowers int                       `json:"demographics_min_followers"`
}

type instagramAspectRatios struct {
	FeedMin string `json:"feed_min"`
	FeedMax string `json:"feed_max"`
	Reels   string `json:"reels"`
	Stories string `json:"stories"`
}

type instagramDailyQuotas struct {
	PostsPer24hMin  int    `json:"posts_per_24h_min"`
	PostsPer24hMax  int    `json:"posts_per_24h_max"`
	PostsPer24hNote string `json:"posts_per_24h_note"`
}

type instagramHashtagBudget struct {
	UniqueHashtags int `json:"unique_hashtags"`
	WindowDays     int `json:"window_days"`
}

type instagramMessagingWindows struct {
	DMStandardHours  int `json:"dm_standard_hours"`
	DMHumanAgentDays int `json:"dm_human_agent_days"`
	PrivateReplyDays int `json:"private_reply_days"`
}

func canonicalPlatformLimits() platformLimitsPayload {
	return platformLimitsPayload{
		SchemaVersion: "1.1.0",
		Threads: threadsPlatformLimits{
			TextMaxChars:     500,
			TextLimitUnit:    "unicode_graphemes_and_utf8_bytes",
			AltTextMaxChars:  1000,
			TopicTagMaxChars: 50,
			CarouselMinItems: 2,
			CarouselMaxItems: 20,
			ChainMaxPosts:    20,
			DailyRollingQuotas: threadsDailyQuotas{
				PostsPer24h:   250,
				RepliesPer24h: 1000,
				DeletesPer24h: 100,
			},
		},
		Instagram: instagramPlatformLimits{
			CaptionMaxChars:          2200,
			AltTextMaxChars:          1000,
			DMTextMaxUTF8Bytes:       1000,
			PrivateReplyMaxUTF8Bytes: 1000,
			CarouselMinItems:         2,
			CarouselMaxItems:         20,
			CarouselSupportsMixed:    true,
			AspectRatios: instagramAspectRatios{
				FeedMin: "4:5",
				FeedMax: "1.91:1",
				Reels:   "9:16",
				Stories: "9:16",
			},
			DailyRollingQuotas: instagramDailyQuotas{
				PostsPer24hMin:  50,
				PostsPer24hMax:  100,
				PostsPer24hNote: "Meta assigns a dynamic rolling 24-hour publishing quota (50 to 100 posts/24h); call ig_get_quota for live remaining capacity.",
			},
			HashtagBudget: instagramHashtagBudget{
				UniqueHashtags: 30,
				WindowDays:     7,
			},
			MessagingWindows: instagramMessagingWindows{
				DMStandardHours:  24,
				DMHumanAgentDays: 7,
				PrivateReplyDays: 7,
			},
			DemographicsMinFollowers: 100,
		},
		RetiredMetrics: map[string]string{
			"impressions":   "views",
			"plays":         "views",
			"video_views":   "views",
			"profile_views": "views",
		},
	}
}

func (s *Server) handlePlatformLimitsResource(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := PlatformLimitsResourceURI
	if req != nil && req.Params != nil && req.Params.URI != "" {
		uri = req.Params.URI
	}
	b, err := json.Marshal(canonicalPlatformLimits())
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
