package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/media"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func (s *Server) resolveIGClient(
	ctx context.Context,
	toolName string,
	accountArg string,
) (accounts.Account, instagram.Client, instagram.Profile, error) {
	return s.resolveIGClientFor(ctx, callMetaFrom(ctx).principal, toolName, accountArg)
}

func (s *Server) resolveIGClientFor(
	ctx context.Context,
	principal string,
	toolName string,
	accountArg string,
) (accounts.Account, instagram.Client, instagram.Profile, error) {
	if s.opts.Accounts == nil {
		return accounts.Account{}, nil, instagram.Profile{}, errs.New(errs.CodeUnavailable, "accounts registry is not configured")
	}
	ref, err := s.opts.Accounts.ResolveInstagram(ctx, principal, accountArg)
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}
	acct, err := s.opts.Accounts.Get(ctx, principal, ref.ID)
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}

	// Enforce per-profile tool availability BEFORE any Meta API call (STORY-16-03 AC6).
	avail := tools.IGAvailability(domain.AuthProfile(acct.AuthProfile), acct.Scopes)
	if a, ok := avail[toolName]; ok && !a.Available {
		code := a.Reason
		if code == "" {
			code = errs.CodeMissingScope
		}
		return accounts.Account{}, nil, instagram.Profile{}, errs.New(
			code,
			fmt.Sprintf("tool %s is unavailable for Instagram account @%s (%s)", toolName, acct.Handle, acct.AuthProfile),
			errs.WithDetails{
				"tool":         toolName,
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
			},
			errs.WithHint(a.Hint),
		)
	}

	client, prof, err := s.opts.Accounts.IGClient(ctx, domain.AccountID(acct.ID))
	if err != nil {
		return accounts.Account{}, nil, instagram.Profile{}, err
	}
	return acct, client, prof, nil
}

func (s *Server) handleIGCallError(ctx context.Context, acct accounts.Account, err error) error {
	if err == nil {
		return nil
	}
	if e, ok := errs.As(err); ok && e.Code == errs.CodeReauthRequired && s.opts.Accounts != nil {
		_ = s.opts.Accounts.SetStatus(ctx, acct.PrincipalID, acct.ID, accounts.StatusReauthRequired)
	}
	return err
}

// ---- ig_me ---------------------------------------------------------------------------

type igMeArgs struct {
	Account string `json:"account"`
}

type igMeOutput struct {
	ID             string `json:"id"`
	Username       string `json:"username"`
	Name           string `json:"name,omitempty"`
	AccountType    string `json:"account_type"`
	FollowersCount int    `json:"followers_count"`
	MediaCount     int    `json:"media_count"`
	AuthProfile    string `json:"auth_profile"`
}

func (s *Server) handleIGMe(ctx context.Context, call Call) (Reply, error) {
	var args igMeArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	acct, client, prof, err := s.resolveIGClient(ctx, "ig_me", args.Account)
	if err != nil {
		return nil, err
	}

	me, err := client.Me(ctx)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	out := igMeOutput{
		ID:             me.ID,
		Username:       me.Username,
		Name:           me.Name,
		AccountType:    me.AccountType,
		FollowersCount: me.FollowersCount,
		MediaCount:     me.MediaCount,
		AuthProfile:    string(prof.Name),
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram @%s (id=%s, type=%s, profile=%s, followers=%d, media=%d)",
		me.Username, me.ID, me.AccountType, prof.Name, me.FollowersCount, me.MediaCount)
	if me.Name != "" {
		_, _ = fmt.Fprintf(&b, "\nname: %s", wrapUntrustedText(me.Name))
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_list_media -------------------------------------------------------------------

type igCaptionUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Text      string `json:"text,omitempty"`
}

type igMediaItemView struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	MediaURL         string              `json:"media_url,omitempty"`
	ThumbnailURL     string              `json:"thumbnail_url,omitempty"`
	ChildrenCount    int                 `json:"children_count,omitempty"`
}

type igListMediaOutput struct {
	Items      []igMediaItemView `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListMedia(ctx context.Context, call Call) (Reply, error) {
	// Parse once without account binding to catch limit / malformed cursor early with zero Meta calls.
	prelim, err := tools.ParseIGListMediaArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_list_media", prelim.Account)
	if err != nil {
		return nil, err
	}

	// Re-validate cursor against the resolved account ID to reject foreign-account cursors.
	parsed, err := tools.ParseIGListMediaArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := client.ListMedia(ctx, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	items := make([]igMediaItemView, 0, len(page.Items))
	for _, m := range page.Items {
		item := igMediaItemView{
			ID:               m.ID,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Permalink:        m.Permalink,
			MediaURL:         m.MediaURL,
			ThumbnailURL:     m.ThumbnailURL,
			ChildrenCount:    m.ChildrenCount,
		}
		if !m.Timestamp.IsZero() {
			item.Timestamp = m.Timestamp.UTC().Format(time.RFC3339)
		}
		if m.Caption != "" {
			item.Caption = &igCaptionUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Text:      m.Caption,
			}
		}
		items = append(items, item)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igListMediaOutput{
		Items:      items,
		NextCursor: nextCursor,
	}

	if parsed.Format == string(FormatCompact) {
		compactItems := make([]CompactIGMediaItem, 0, len(items))
		for _, it := range items {
			caption := ""
			if it.Caption != nil {
				caption = it.Caption.Text
			}
			compactItems = append(compactItems, CompactIGMediaItem{
				ID:        it.ID,
				Timestamp: it.Timestamp,
				MediaType: it.MediaType,
				Caption:   caption,
				Permalink: it.Permalink,
			})
		}
		return Result{
			Text:       FormatCompactIGMedia(compactItems, nextCursor),
			Structured: out,
		}, nil
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram media (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", it.ID, it.MediaType)
		if it.Timestamp != "" {
			_, _ = fmt.Fprintf(&b, " at=%s", it.Timestamp)
		}
		if it.Permalink != "" {
			_, _ = fmt.Fprintf(&b, " permalink=%s", it.Permalink)
		}
		if it.Caption != nil && it.Caption.Text != "" {
			_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(it.Caption.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- ig_get_quota --------------------------------------------------------------------

type igGetQuotaArgs struct {
	Account string `json:"account"`
}

type igGetQuotaOutput struct {
	Bucket        string               `json:"bucket"`
	Limit         int                  `json:"limit"`
	WindowSeconds int                  `json:"window_seconds"`
	Used          int                  `json:"used"`
	Reserved      int                  `json:"reserved"`
	Remaining     int                  `json:"remaining"`
	ResetsAt      *string              `json:"resets_at"`
	Source        string               `json:"source"`
	FetchedAt     string               `json:"fetched_at"`
	HashtagBudget *igHashtagBudgetView `json:"hashtag_budget,omitempty"`
}

func (s *Server) buildIGQuotaOutput(ctx context.Context, principal, accountArg string) (igGetQuotaOutput, error) {
	acct, client, _, err := s.resolveIGClientFor(ctx, principal, "ig_get_quota", accountArg)
	if err != nil {
		return igGetQuotaOutput{}, err
	}

	hb, _ := s.igHashtagBudget(ctx, principal, acct.ID)

	if s.opts.Guard != nil {
		st, gErr := s.opts.Guard.IGQuota(ctx, acct.ID)
		if gErr != nil {
			return igGetQuotaOutput{}, s.handleIGCallError(ctx, acct, gErr)
		}
		return igGetQuotaOutput{
			Bucket:        string(st.Bucket),
			Limit:         st.Limit,
			WindowSeconds: st.WindowSeconds,
			Used:          st.Used,
			Reserved:      st.Reserved,
			Remaining:     st.Remaining,
			ResetsAt:      formatOptionalTime(st.ResetsAt),
			Source:        st.Source,
			FetchedAt:     st.FetchedAt.UTC().Format(time.RFC3339),
			HashtagBudget: hb,
		}, nil
	}

	lim, err := client.PublishingLimit(ctx)
	if err != nil {
		return igGetQuotaOutput{}, s.handleIGCallError(ctx, acct, err)
	}
	remaining := lim.Total - lim.Used
	if remaining < 0 {
		remaining = 0
	}
	fetchedAt := lim.FetchedAt
	if fetchedAt.IsZero() {
		fetchedAt = s.now()
	}
	return igGetQuotaOutput{
		Bucket:        string(domain.BucketIGPosts),
		Limit:         lim.Total,
		WindowSeconds: int(lim.Window.Seconds()),
		Used:          lim.Used,
		Reserved:      0,
		Remaining:     remaining,
		ResetsAt:      nil,
		Source:        "api",
		FetchedAt:     fetchedAt.UTC().Format(time.RFC3339),
		HashtagBudget: hb,
	}, nil
}

func (s *Server) handleIGGetQuota(ctx context.Context, call Call) (Reply, error) {
	var args igGetQuotaArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	principal := callMetaFrom(ctx).principal
	out, err := s.buildIGQuotaOutput(ctx, principal, args.Account)
	if err != nil {
		return nil, err
	}
	return Result{Structured: out}, nil
}

// ---- ig_publish (STORY-16-06, STORY-21-01, STORY-21-02, STORY-21-04) -----------------

type igPublishPeekArgs struct {
	Account string `json:"account"`
}

type igPublishOutput struct {
	OpID              string   `json:"op_id"`
	Kind              string   `json:"kind,omitempty"`
	Account           string   `json:"account,omitempty"`
	Phase             string   `json:"phase"`
	ConfirmChannel    string   `json:"confirm_channel,omitempty"`
	MediaID           string   `json:"media_id,omitempty"`
	Permalink         string   `json:"permalink,omitempty"`
	FirstCommentID    string   `json:"first_comment_id,omitempty"`
	FirstCommentError string   `json:"first_comment_error,omitempty"`
	ApprovalURL       string   `json:"approval_url,omitempty"`
	ExpiresAt         string   `json:"expires_at,omitempty"`
	ScheduledAt       string   `json:"scheduled_at,omitempty"`
	JobID             string   `json:"job_id,omitempty"`
	PreviewText       string   `json:"preview_text,omitempty"`
	PayloadDigest     string   `json:"payload_digest,omitempty"`
	PlannedCalls      []string `json:"planned_calls,omitempty"`
}

type igPreviewItem struct {
	MediaID  string             `json:"media_id,omitempty"`
	URL      string             `json:"url,omitempty"`
	Kind     string             `json:"kind,omitempty"`
	AltText  string             `json:"alt_text,omitempty"`
	UserTags []domain.IGUserTag `json:"user_tags,omitempty"`
	SHA256   string             `json:"sha256,omitempty"`
	Width    int                `json:"width,omitempty"`
	Height   int                `json:"height,omitempty"`
}

type igPreview struct {
	Platform                 string                `json:"platform"`
	Account                  string                `json:"account,omitempty"`
	Kind                     string                `json:"kind"`
	Caption                  string                `json:"caption,omitempty"`
	AltText                  string                `json:"alt_text,omitempty"`
	ShareToFeed              *bool                 `json:"share_to_feed,omitempty"`
	Cover                    *igPreviewItem        `json:"cover,omitempty"`
	Items                    []igPreviewItem       `json:"items"`
	TrialParams              *domain.IGTrialParams `json:"trial_params,omitempty"`
	Collaborators            []string              `json:"collaborators,omitempty"`
	UserTags                 []domain.IGUserTag    `json:"user_tags,omitempty"`
	LocationID               string                `json:"location_id,omitempty"`
	ThumbOffset              *int                  `json:"thumb_offset,omitempty"`
	IsAIGenerated            bool                  `json:"is_ai_generated,omitempty"`
	IsPaidPartnership        bool                  `json:"is_paid_partnership,omitempty"`
	BrandedContentSponsorIDs []string              `json:"branded_content_sponsor_ids,omitempty"`
	AudioConfiguration       *domain.IGAudioConfig `json:"audio_configuration,omitempty"`
	FirstComment             string                `json:"first_comment,omitempty"`
	ScheduleAt               string                `json:"schedule_at,omitempty"`
}

func (s *Server) buildIGPreviewItem(ctx context.Context, principal string, ref domain.MediaRef) igPreviewItem {
	pi := igPreviewItem{
		MediaID: ref.StagedID,
		URL:     ref.URL,
		Kind:    string(ref.Kind),
		AltText: ref.AltText,
		SHA256:  ref.SHA256,
	}
	if ref.StagedID != "" && s.opts.Stager != nil {
		if sm, err := s.opts.Stager.Get(ctx, principal, ref.StagedID); err == nil {
			if pi.SHA256 == "" {
				pi.SHA256 = sm.SHA256
			}
			pi.Width = sm.Width
			pi.Height = sm.Height
		}
	}
	return pi
}

func (s *Server) buildIGPreview(ctx context.Context, principal string, acct accounts.Account, intent domain.IGPostIntent) string {
	items := make([]igPreviewItem, 0, len(intent.Items))
	for i, ref := range intent.Items {
		pi := s.buildIGPreviewItem(ctx, principal, ref)
		if pi.AltText == "" && intent.ItemAltTexts != nil {
			pi.AltText = intent.ItemAltTexts[i]
		}
		if intent.ItemUserTags != nil && len(intent.ItemUserTags[i]) > 0 {
			pi.UserTags = intent.ItemUserTags[i]
		}
		items = append(items, pi)
	}
	var cover *igPreviewItem
	if intent.Cover != nil {
		c := s.buildIGPreviewItem(ctx, principal, *intent.Cover)
		cover = &c
	}
	schedStr := ""
	if intent.ScheduleAt != nil {
		schedStr = intent.ScheduleAt.UTC().Format(time.RFC3339)
	}
	b, err := json.Marshal(igPreview{
		Platform:                 "instagram",
		Account:                  acct.Handle,
		Kind:                     string(intent.IGKind),
		Caption:                  intent.Caption,
		AltText:                  intent.AltText,
		ShareToFeed:              intent.ShareToFeed,
		Cover:                    cover,
		Items:                    items,
		TrialParams:              intent.TrialParams,
		Collaborators:            intent.Collaborators,
		UserTags:                 intent.UserTags,
		LocationID:               intent.LocationID,
		ThumbOffset:              intent.ThumbOffset,
		IsAIGenerated:            intent.IsAIGenerated,
		IsPaidPartnership:        intent.IsPaidPartnership,
		BrandedContentSponsorIDs: intent.BrandedContentSponsorIDs,
		AudioConfiguration:       intent.AudioConfiguration,
		FirstComment:             intent.FirstComment,
		ScheduleAt:               schedStr,
	})
	if err != nil {
		return fmt.Sprintf("Publish Instagram %s as @%s", intent.IGKind, acct.Handle)
	}
	return string(b)
}

func isIGLocalFileRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return false
	}
	return strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "./") ||
		strings.HasPrefix(s, "../")
}

func buildIGPlannedCalls(acct accounts.Account, intent domain.IGPostIntent) []string {
	seg := strings.TrimSpace(acct.MetaUserID)
	if seg == "" {
		seg = "me"
	}
	var calls []string
	if intent.ScheduleAt != nil {
		calls = append(calls, fmt.Sprintf("ENQUEUE publish_scheduled at %s", intent.ScheduleAt.UTC().Format(time.RFC3339)))
	}
	switch intent.IGKind {
	case domain.IGKindCarousel:
		for i, item := range intent.Items {
			mt := "IMAGE"
			if item.Kind == domain.MediaKindVideo {
				mt = "VIDEO"
			}
			if isIGLocalFileRef(item.URL) {
				calls = append(calls, fmt.Sprintf("POST /%s/media (child %d/%d, media_type=%s, is_carousel_item=true, upload_type=resumable)", seg, i+1, len(intent.Items), mt))
				calls = append(calls, fmt.Sprintf("POST /ig-api-upload/{container_id} (child %d/%d)", i+1, len(intent.Items)))
			} else {
				calls = append(calls, fmt.Sprintf("POST /%s/media (child %d/%d, media_type=%s, is_carousel_item=true)", seg, i+1, len(intent.Items), mt))
			}
		}
		calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=CAROUSEL, children=%d)", seg, len(intent.Items)))
	case domain.IGKindImage:
		calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=IMAGE)", seg))
	case domain.IGKindVideo, domain.IGKindReel:
		if len(intent.Items) > 0 && isIGLocalFileRef(intent.Items[0].URL) {
			calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=REELS, upload_type=resumable)", seg))
			calls = append(calls, "POST /ig-api-upload/{container_id}")
		} else {
			calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=REELS)", seg))
		}
	case domain.IGKindStory:
		if len(intent.Items) > 0 && isIGLocalFileRef(intent.Items[0].URL) {
			calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=STORIES, upload_type=resumable)", seg))
			calls = append(calls, "POST /ig-api-upload/{container_id}")
		} else {
			calls = append(calls, fmt.Sprintf("POST /%s/media (media_type=STORIES)", seg))
		}
	}
	calls = append(calls, fmt.Sprintf("POST /%s/media_publish", seg))
	if intent.FirstComment != "" {
		calls = append(calls, "POST /{media_id}/comments")
	}
	return calls
}

func hasIGScope(scopes []string, want string) bool {
	for _, sc := range scopes {
		if strings.EqualFold(strings.TrimSpace(sc), want) {
			return true
		}
	}
	return false
}

func collectIGIntentStagedIDs(intent domain.IGPostIntent) []string {
	ids := collectMediaStagedIDs(intent.Items)
	if intent.Cover != nil && strings.TrimSpace(intent.Cover.StagedID) != "" {
		ids = append(ids, strings.TrimSpace(intent.Cover.StagedID))
	}
	return ids
}

func (s *Server) handleIGPublish(ctx context.Context, call Call) (Reply, error) {
	var peek igPublishPeekArgs
	if len(call.Args) > 0 && string(call.Args) != "null" {
		_ = json.Unmarshal(call.Args, &peek)
	}

	// Per-profile & scope availability check runs BEFORE any Meta call or media probe (STORY-16-03 AC6).
	acct, _, _, err := s.resolveIGClient(ctx, "ig_publish", peek.Account)
	if err != nil {
		return nil, err
	}

	meta := callMetaFrom(ctx)
	principal := meta.principal
	now := s.now()

	var lookup media.Lookup
	if s.opts.Stager != nil {
		lookup = s.opts.Stager.LookupFor(ctx, principal)
	}

	// Validate arguments, media constraints, and schedule_at bounds BEFORE quota, operation creation, upload, or Meta calls.
	intent, err := tools.ParseIGPublishAt(call.Args, lookup, now)
	if err != nil {
		return nil, err
	}

	// STORY-29-04 / NFR-29-2: Validate local video paths early and hard-block local file
	// uploads in remote mode before any filesystem access, confirmation prompt, or Meta call.
	remoteMode := s.opts.Config.Mode == "remote"
	for _, item := range intent.Items {
		localPath := ""
		if strings.TrimSpace(item.StagedID) == "" && isIGLocalFileRef(item.URL) {
			localPath = strings.TrimSpace(item.URL)
		} else if strings.TrimSpace(item.StagedID) != "" && strings.TrimSpace(item.URL) == "" && s.opts.Stager != nil {
			if sm, gErr := s.opts.Stager.Get(ctx, principal, strings.TrimSpace(item.StagedID)); gErr == nil && strings.TrimSpace(sm.LocalPath) != "" {
				localPath = strings.TrimSpace(sm.LocalPath)
			}
		}
		if localPath != "" {
			if _, inspectErr := media.InspectLocalVideoFile(localPath, remoteMode, media.MaxVideoBytes); inspectErr != nil {
				return nil, inspectErr
			}
		}
	}

	// FR-202: Paid partnership / branded content tags are not supported on ig_login.
	if (intent.IsPaidPartnership || len(intent.BrandedContentSponsorIDs) > 0) && domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return nil, errs.New(
			errs.CodeUnsupportedProfile,
			"is_paid_partnership and branded_content_sponsor_ids are not supported on Instagram Login (ig_login) accounts",
			errs.WithDetails{
				"tool":         "ig_publish",
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
				"field":        "is_paid_partnership",
			},
			errs.WithHint("Connect via Facebook Login (fb_login_page) or Unified Meta Login (unified) to publish paid partnership or branded content."),
		)
	}

	// STORY-30-03: Reels audio_configuration is not supported on ig_login.
	if intent.AudioConfiguration != nil && domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return nil, errs.New(
			errs.CodeUnsupportedProfile,
			"audio_configuration is not supported on Instagram Login (ig_login) accounts",
			errs.WithDetails{
				"tool":         "ig_publish",
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
				"field":        "audio_configuration",
			},
			errs.WithHint("Connect via Facebook Login (fb_login_page) or Unified Meta Login (unified) to publish Reels with audio_configuration."),
		)
	}

	// STORY-30-03: Atomic first_comment requires comment management scope before confirmation.
	if intent.FirstComment != "" {
		reqScope := "instagram_manage_comments"
		if domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
			reqScope = "instagram_business_manage_comments"
		}
		if !hasIGScope(acct.Scopes, reqScope) {
			return nil, errs.New(
				errs.CodeMissingScope,
				fmt.Sprintf("first_comment requires permission %s on Instagram account @%s (%s)", reqScope, acct.Handle, acct.AuthProfile),
				errs.WithDetails{
					"tool":           "ig_publish",
					"account":        acct.Handle,
					"auth_profile":   acct.AuthProfile,
					"field":          "first_comment",
					"missing_scopes": []string{reqScope},
				},
				errs.WithHint(fmt.Sprintf("grant missing scope(s): %s", reqScope)),
			)
		}
	}

	digest, err := domain.PayloadDigest(intent)
	if err != nil {
		return nil, errs.InvalidArgument("arguments", err.Error())
	}

	// FR-205 / STORY-21-04: dry_run (or global --dry-run) runs full pre-flight checks and returns DRY_RUN with zero Meta writes or confirmation prompts.
	if intent.DryRun || s.isDryRun() {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}
		preview := s.buildIGPreview(ctx, principal, acct, intent)
		out := igPublishOutput{
			Kind:          string(intent.IGKind),
			Account:       acct.Handle,
			Phase:         "DRY_RUN",
			PreviewText:   preview,
			PayloadDigest: digest,
			PlannedCalls:  buildIGPlannedCalls(acct, intent),
		}
		if intent.ScheduleAt != nil {
			out.ScheduledAt = intent.ScheduleAt.UTC().Format(time.RFC3339)
		}
		return Result{
			Text:       fmt.Sprintf("Dry run for Instagram %s as @%s (no Meta API calls made).\n%s", intent.IGKind, acct.Handle, preview),
			Structured: out,
		}, nil
	}

	if s.opts.Ops == nil || s.opts.Gate == nil {
		return nil, errs.New(errs.CodeUnavailable, "publishing confirmation services are not configured")
	}

	isRoundTwo := call.Responses != nil || call.State != ""
	gateIn := confirm.GateInput{
		Class:           confirm.ClassWrite,
		Caps:            meta.caps,
		Era:             confirm.ParseEra(meta.era),
		Transport:       meta.transport,
		Mode:            confirm.Mode(s.opts.Config.Mode),
		ToolCodeEnabled: s.opts.ToolCodeEnabled,
		Source:          confirm.SourceInteractive,
		Now:             now,
	}

	if !isRoundTwo {
		if s.opts.Breaker != nil {
			if err := s.opts.Breaker.Check(ctx, acct.ID, domain.BucketIGPosts); err != nil {
				return nil, err
			}
		}

		preview := s.buildIGPreview(ctx, principal, acct, intent)
		op, prepErr := s.opts.Ops.Prepare(ctx, ops.PrepareInput{
			Principal: principal,
			AccountID: acct.ID,
			Intent:    intent,
			Preview:   preview,
			Actor:     ops.ActorAgent,
		})
		if prepErr != nil {
			return nil, prepErr
		}
		if intent.ScheduleAt != nil && s.opts.DB != nil {
			schedStr := intent.ScheduleAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
			if _, updErr := s.opts.DB.SQL().ExecContext(ctx,
				`UPDATE operations SET scheduled_at = ? WHERE id = ?`,
				schedStr, op.ID,
			); updErr != nil {
				_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "schedule_persist_failed")
				return nil, errs.New(errs.CodeInternal, fmt.Sprintf("persist scheduled_at: %v", updErr))
			}
			op.ScheduledAt = intent.ScheduleAt.UTC()
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(op.ID))

		// Reserve ig_posts quota bound to op.ID (uses fresh snapshot without Meta call when available).
		if err := s.reserveOpQuota(ctx, acct.ID, op.ID, intent, 1); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "quota_reserve_failed")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, err
		}

		// Attach staged media items (including optional cover_media_id) to op.ID so they cannot be released while active.
		if err := s.attachStagedMedia(ctx, principal, op.ID, collectIGIntentStagedIDs(intent)); err != nil {
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "media_attach_failed")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, err
		}

		gateIn.Op = confirm.OpMeta{
			ID:        op.ID,
			Digest:    op.PayloadDigest,
			Principal: op.PrincipalID,
			Preview:   op.PreviewText,
			ExpiresAt: op.ExpiresAt,
		}
		dec := s.opts.Gate.Decide(gateIn)
		s.recordGateAudit(ctx, principal, ops.ActorAgent, op.ID, dec)

		switch d := dec.(type) {
		case confirm.NeedInput:
			return NeedInput{
				Form: Form{
					Message: d.Form.Message,
					Schema:  d.Form.Schema,
				},
				State: d.RequestState,
			}, nil
		case confirm.Pending:
			if d.Channel == confirm.ChannelApprovalLink && s.opts.LinkIssuer != nil {
				_, approvalURL, expiresAt, linkErr := s.opts.LinkIssuer.Issue(ctx, op)
				if linkErr != nil {
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "approval_link_failed")
					s.releaseOpQuota(ctx, op.ID, intent)
					return nil, linkErr
				}
				expStr := expiresAt.UTC().Format(time.RFC3339)
				out := igPublishOutput{
					OpID:           op.ID,
					Kind:           string(intent.IGKind),
					Account:        acct.Handle,
					Phase:          string(op.Phase),
					ConfirmChannel: string(confirm.ChannelApprovalLink),
					ApprovalURL:    approvalURL,
					ExpiresAt:      expStr,
				}
				if intent.ScheduleAt != nil {
					out.ScheduledAt = intent.ScheduleAt.UTC().Format(time.RFC3339)
				}
				return Result{
					Text: fmt.Sprintf("Human approval required. Open this link to review and approve operation %s (expires %s): %s\nPoll operation_get or subscribe to %s for updates.", op.ID, expStr, approvalURL, ops.OperationResourceURI(op.ID)),
					Structured: out,
				}, nil
			}
			if d.Channel == confirm.ChannelToolCode {
				s.rememberOpMeta(op)
				reqRes, codeErr := s.opts.Ops.RequestCode(ctx, principal, op.ID, confirm.Mode(s.opts.Config.Mode), s.opts.ToolCodeEnabled)
				if codeErr != nil {
					s.forgetOpMeta(op.ID)
					_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "tool_code_failed")
					s.releaseOpQuota(ctx, op.ID, intent)
					return nil, codeErr
				}
				out := igPublishOutput{
					OpID:           reqRes.OpID,
					Kind:           string(intent.IGKind),
					Account:        acct.Handle,
					Phase:          string(reqRes.Phase),
					ConfirmChannel: reqRes.Channel,
				}
				if intent.ScheduleAt != nil {
					out.ScheduledAt = intent.ScheduleAt.UTC().Format(time.RFC3339)
				}
				return Result{
					Text:       reqRes.Instruction,
					Structured: out,
				}, nil
			}
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "confirmation_channel_unavailable")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, errs.New(
				errs.CodeConfirmationDenied,
				"no_confirmation_channel",
				errs.WithDetails{"reason": "no_confirmation_channel"},
				errs.WithHint("approval_link is not configured; use an MCP client with MRTR or elicitation form support"),
			)
		case confirm.Deny:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, d.Reason)
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, d.Err()
		case confirm.Proceed:
			return s.finishIGPublish(ctx, acct, intent, d.Approval)
		default:
			_, _ = s.opts.Ops.CancelForPrincipal(ctx, principal, op.ID, ops.ActorSystem, "unexpected_gate_decision")
			s.releaseOpQuota(ctx, op.ID, intent)
			return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
		}
	}

	// Round two: verify single-use PREPARED state and confirm.Gate cryptographic state.
	opID, ok := peekStateOpID(call.State)
	if !ok {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state is invalid")
	}

	opView, err := s.opts.Ops.Get(ctx, principal, opID)
	if err != nil {
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation state does not match an active operation")
	}
	if opView.Phase != domain.PREPARED {
		return nil, errs.New(
			errs.CodeConfirmationMismatch,
			fmt.Sprintf("operation %s is no longer PREPARED (phase %s)", opID, opView.Phase),
		)
	}

	gateIn.Op = confirm.OpMeta{
		ID:        opID,
		Digest:    digest,
		Principal: principal,
		Preview:   opView.PreviewText,
	}
	if opView.ExpiresAt != nil {
		gateIn.Op.ExpiresAt = opView.ExpiresAt.UTC()
	}
	gateIn.RequestState = call.State
	gateIn.Responses = mapElicitResponse(call.Responses)

	dec := s.opts.Gate.Decide(gateIn)
	s.recordGateAudit(ctx, principal, ops.HumanActor(principal), opID, dec)

	switch d := dec.(type) {
	case confirm.Proceed:
		return s.finishIGPublish(ctx, acct, intent, d.Approval)
	case confirm.Deny:
		if d.Reason == "rejected_by_human" {
			rejOp, rejErr := s.opts.Ops.Reject(ctx, opID, principal)
			if rejErr != nil {
				return nil, rejErr
			}
			s.releaseOpQuota(ctx, opID, intent)
			s.notifyResourceUpdated(ctx, ops.OperationResourceURI(rejOp.ID))
			return Result{
				Structured: igPublishOutput{
					OpID:    rejOp.ID,
					Kind:    string(intent.IGKind),
					Account: acct.Handle,
					Phase:   string(rejOp.Phase),
				},
			}, nil
		}
		return nil, d.Err()
	case confirm.NeedInput, confirm.Pending:
		return nil, errs.New(errs.CodeConfirmationMismatch, "confirmation round two did not produce a final decision")
	default:
		return nil, errs.New(errs.CodeInternal, "unexpected confirmation gate decision")
	}
}

func (s *Server) finishIGPublish(ctx context.Context, acct accounts.Account, intent domain.IGPostIntent, approval confirm.Approval) (Reply, error) {
	if intent.ScheduleAt != nil {
		if s.opts.StateCodec == nil || s.opts.Jobs == nil {
			return nil, errs.New(errs.CodeUnavailable, "scheduler is not configured")
		}
		schedOp, jobID, err := s.opts.Ops.Schedule(ctx, approval, *intent.ScheduleAt, s.opts.StateCodec, s.opts.Jobs)
		if err != nil {
			return nil, err
		}
		s.notifyResourceUpdated(ctx, ops.OperationResourceURI(schedOp.ID))
		return Result{
			Structured: igPublishOutput{
				OpID:           schedOp.ID,
				Kind:           string(intent.IGKind),
				Account:        acct.Handle,
				Phase:          string(schedOp.Phase),
				ConfirmChannel: approval.Channel(),
				ScheduledAt:    schedOp.ScheduledAt.UTC().Format(time.RFC3339),
				JobID:          string(jobID),
			},
		}, nil
	}

	approvedOp, err := s.opts.Ops.Approve(ctx, approval)
	if err != nil {
		return nil, err
	}
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))

	if s.opts.Executor == nil {
		return nil, errs.New(errs.CodeUnavailable, "publish executor is not configured")
	}

	finalOp, execErr := s.opts.Executor.Execute(ctx, approval)
	s.notifyResourceUpdated(ctx, ops.OperationResourceURI(approvedOp.ID))
	if execErr != nil {
		return nil, execErr
	}

	out := igPublishOutput{
		OpID:           finalOp.ID,
		Kind:           string(intent.IGKind),
		Account:        acct.Handle,
		Phase:          string(finalOp.Phase),
		ConfirmChannel: finalOp.ConfirmChannel,
		MediaID:        finalOp.MediaID,
		Permalink:      finalOp.Permalink,
	}
	if pubRes, ok := publish.ParseIGPublishResult(finalOp); ok {
		out.FirstCommentID = pubRes.FirstCommentID
		out.FirstCommentError = pubRes.FirstCommentError
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram %s operation %s %s", intent.IGKind, finalOp.ID, finalOp.Phase)
	if finalOp.MediaID != "" {
		_, _ = fmt.Fprintf(&b, " (media_id=%s)", finalOp.MediaID)
	}
	if finalOp.Permalink != "" {
		_, _ = fmt.Fprintf(&b, "\npermalink: %s", finalOp.Permalink)
	}
	if out.FirstCommentID != "" {
		_, _ = fmt.Fprintf(&b, "\nfirst_comment_id: %s", out.FirstCommentID)
	}
	if out.FirstCommentError != "" {
		_, _ = fmt.Fprintf(&b, "\nfirst_comment_error: %s", out.FirstCommentError)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}
