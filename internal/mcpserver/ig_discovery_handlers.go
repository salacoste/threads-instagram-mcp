package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// igHashtagBudgetView represents the rolling 30/7d Instagram hashtag search budget
// returned by ig_search_hashtag and exposed via igHashtagBudget for ig_get_quota.
type igHashtagBudgetView struct {
	Used      int    `json:"used"`
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
	ResetsAt  string `json:"resets_at,omitempty"`
}

func makeIGHashtagBudgetView(st store.HashtagBudgetStatus) igHashtagBudgetView {
	v := igHashtagBudgetView{
		Used:      st.Used,
		Limit:     st.Limit,
		Remaining: st.Remaining,
	}
	if !st.ResetsAt.IsZero() {
		v.ResetsAt = st.ResetsAt.UTC().Format(time.RFC3339)
	}
	return v
}

// igHashtagBudget queries the rolling 30/7d hashtag budget status for (principal, acctID).
// Exposed as an internal Server helper so Gate 7B can attach hashtag_budget to ig_get_quota.
func (s *Server) igHashtagBudget(ctx context.Context, principal, acctID string) (*igHashtagBudgetView, error) {
	if s.opts.DB == nil {
		return nil, nil
	}
	st, err := store.NewHashtagBudgetStore(s.opts.DB).BudgetStatus(ctx, principal, acctID, s.now())
	if err != nil {
		return nil, err
	}
	v := makeIGHashtagBudgetView(st)
	return &v, nil
}

func (s *Server) resolveIGDiscoveryClient(
	ctx context.Context,
	toolName string,
	accountArg string,
	rejectIGLogin bool,
) (accounts.Account, instagram.DiscoveryClient, error) {
	acct, client, _, err := s.resolveIGClient(ctx, toolName, accountArg)
	if err != nil {
		return accounts.Account{}, nil, err
	}
	if rejectIGLogin && domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return accounts.Account{}, nil, errs.New(
			errs.CodeUnsupportedProfile,
			fmt.Sprintf("tool %s is not supported on Instagram Login (ig_login) accounts", toolName),
			errs.WithDetails{
				"tool":         toolName,
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
			},
			errs.WithHint("connect this Instagram account via Facebook Login (fb_login_page) or Unified (unified) auth profile to use this endpoint"),
		)
	}
	dc, ok := client.(instagram.DiscoveryClient)
	if !ok {
		return accounts.Account{}, nil, errs.New(errs.CodeUnavailable, "instagram discovery client is not available")
	}
	return acct, dc, nil
}

func makeOptionalIGUntrusted(v string) *igCaptionUntrusted {
	if v == "" {
		return nil
	}
	return &igCaptionUntrusted{
		Untrusted: true,
		Source:    untrustedSource,
		Notice:    untrustedNotice,
		Text:      v,
	}
}

// ---- ig_business_discovery (STORY-22-01 / FR-206) ------------------------------------

type igBusinessDiscoveryUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Username  string `json:"username,omitempty"`
	Name      string `json:"name,omitempty"`
	Biography string `json:"biography,omitempty"`
	Website   string `json:"website,omitempty"`
}

type igBusinessDiscoveryMediaView struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	LikeCount        *int                `json:"like_count,omitempty"`
	CommentsCount    *int                `json:"comments_count,omitempty"`
}

type igBusinessDiscoveryOutput struct {
	ID                string                         `json:"id,omitempty"`
	FollowersCount    int                            `json:"followers_count"`
	FollowsCount      int                            `json:"follows_count,omitempty"`
	MediaCount        int                            `json:"media_count"`
	ProfilePictureURL string                         `json:"profile_picture_url,omitempty"`
	Untrusted         igBusinessDiscoveryUntrusted   `json:"untrusted"`
	Media             []igBusinessDiscoveryMediaView `json:"media"`
	NextCursor        string                         `json:"next_cursor,omitempty"`
	FallbackUsed      bool                           `json:"fallback_used,omitempty"`
}

func (s *Server) handleIGBusinessDiscovery(ctx context.Context, call Call) (Reply, error) {
	prelim, err := tools.ParseIGBusinessDiscoveryArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, dc, err := s.resolveIGDiscoveryClient(ctx, "ig_business_discovery", prelim.Account, true)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGBusinessDiscoveryArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	res, err := dc.BusinessDiscovery(ctx, acct.MetaUserID, parsed.Username, parsed.MediaLimit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	mediaViews := make([]igBusinessDiscoveryMediaView, 0, len(res.Media))
	for _, m := range res.Media {
		mv := igBusinessDiscoveryMediaView{
			ID:               m.ID,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Caption:          makeOptionalIGUntrusted(m.Caption),
			Permalink:        m.Permalink,
			LikeCount:        m.LikeCount,
			CommentsCount:    m.CommentsCount,
		}
		if !m.Timestamp.IsZero() {
			mv.Timestamp = m.Timestamp.UTC().Format(time.RFC3339)
		}
		mediaViews = append(mediaViews, mv)
	}

	nextCursor := ""
	if res.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), res.After)
	}

	out := igBusinessDiscoveryOutput{
		ID:                res.ID,
		FollowersCount:    res.FollowersCount,
		FollowsCount:      res.FollowsCount,
		MediaCount:        res.MediaCount,
		ProfilePictureURL: res.ProfilePictureURL,
		Untrusted: igBusinessDiscoveryUntrusted{
			Untrusted: true,
			Source:    untrustedSource,
			Notice:    untrustedNotice,
			Username:  res.Username,
			Name:      res.Name,
			Biography: res.Biography,
			Website:   res.Website,
		},
		Media:        mediaViews,
		NextCursor:   nextCursor,
		FallbackUsed: res.FallbackUsed,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram business discovery %s (followers=%d, media=%d)",
		wrapUntrustedText(res.Username), res.FollowersCount, res.MediaCount)
	if res.Name != "" {
		_, _ = fmt.Fprintf(&b, "\nname: %s", wrapUntrustedText(res.Name))
	}
	if res.Biography != "" {
		_, _ = fmt.Fprintf(&b, "\nbiography: %s", wrapUntrustedText(res.Biography))
	}
	if res.Website != "" {
		_, _ = fmt.Fprintf(&b, "\nwebsite: %s", wrapUntrustedText(res.Website))
	}
	if len(mediaViews) > 0 {
		_, _ = fmt.Fprintf(&b, "\nmedia (%d):", len(mediaViews))
		for _, mv := range mediaViews {
			_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", mv.ID, mv.MediaType)
			if mv.Timestamp != "" {
				_, _ = fmt.Fprintf(&b, " at=%s", mv.Timestamp)
			}
			if mv.Caption != nil && mv.Caption.Text != "" {
				_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(mv.Caption.Text))
			}
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{Text: b.String(), Structured: out}, nil
}

// ---- ig_get_media (STORY-22-01 / FR-209) ---------------------------------------------

type igMediaChildView struct {
	ID           string `json:"id"`
	MediaType    string `json:"media_type,omitempty"`
	MediaURL     string `json:"media_url,omitempty"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
}

type igGetMediaOutput struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	MediaURL         string              `json:"media_url,omitempty"`
	ThumbnailURL     string              `json:"thumbnail_url,omitempty"`
	LikeCount        *int                `json:"like_count,omitempty"`
	CommentsCount    *int                `json:"comments_count,omitempty"`
	Children         []igMediaChildView  `json:"children,omitempty"`
	FallbackUsed     bool                `json:"fallback_used,omitempty"`
}

func (s *Server) handleIGGetMedia(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGGetMediaArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, dc, err := s.resolveIGDiscoveryClient(ctx, "ig_get_media", parsed.Account, false)
	if err != nil {
		return nil, err
	}

	detail, err := dc.GetMedia(ctx, parsed.MediaID)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	var children []igMediaChildView
	if len(detail.Children) > 0 {
		children = make([]igMediaChildView, 0, len(detail.Children))
		for _, ch := range detail.Children {
			children = append(children, igMediaChildView{
				ID:           ch.ID,
				MediaType:    ch.MediaType,
				MediaURL:     ch.MediaURL,
				ThumbnailURL: ch.ThumbnailURL,
			})
		}
	}

	ts := ""
	if !detail.Timestamp.IsZero() {
		ts = detail.Timestamp.UTC().Format(time.RFC3339)
	}

	out := igGetMediaOutput{
		ID:               detail.ID,
		MediaType:        detail.MediaType,
		MediaProductType: detail.MediaProductType,
		Caption:          makeOptionalIGUntrusted(detail.Caption),
		Permalink:        detail.Permalink,
		Timestamp:        ts,
		MediaURL:         detail.MediaURL,
		ThumbnailURL:     detail.ThumbnailURL,
		LikeCount:        detail.LikeCount,
		CommentsCount:    detail.CommentsCount,
		Children:         children,
		FallbackUsed:     detail.FallbackUsed,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram media %s (type=%s", detail.ID, detail.MediaType)
	if detail.MediaProductType != "" {
		_, _ = fmt.Fprintf(&b, ", product=%s", detail.MediaProductType)
	}
	if detail.LikeCount != nil {
		_, _ = fmt.Fprintf(&b, ", likes=%d", *detail.LikeCount)
	}
	if detail.CommentsCount != nil {
		_, _ = fmt.Fprintf(&b, ", comments=%d", *detail.CommentsCount)
	}
	b.WriteString(")")
	if detail.Permalink != "" {
		_, _ = fmt.Fprintf(&b, "\npermalink: %s", detail.Permalink)
	}
	if detail.Caption != "" {
		_, _ = fmt.Fprintf(&b, "\ncaption: %s", wrapUntrustedText(detail.Caption))
	}

	return Result{Text: b.String(), Structured: out}, nil
}

// ---- ig_search_hashtag (STORY-22-02 / FR-207) ----------------------------------------

type igSearchHashtagOutput struct {
	HashtagID     string               `json:"hashtag_id"`
	NormalizedTag string               `json:"normalized_tag"`
	Cached        bool                 `json:"cached"`
	HashtagBudget *igHashtagBudgetView `json:"hashtag_budget,omitempty"`
}

func (s *Server) handleIGSearchHashtag(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGSearchHashtagArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, dc, err := s.resolveIGDiscoveryClient(ctx, "ig_search_hashtag", parsed.Account, true)
	if err != nil {
		return nil, err
	}

	var (
		hashtagID string
		cached    bool
		budget    *igHashtagBudgetView
	)

	if s.opts.DB != nil {
		principal := callMetaFrom(ctx).principal
		budgetStore := store.NewHashtagBudgetStore(s.opts.DB)
		res, bErr := budgetStore.LookupOrReserve(
			ctx,
			principal,
			acct.ID,
			parsed.NormalizedTag,
			s.now(),
			func(fetchCtx context.Context) (string, error) {
				sr, sErr := dc.SearchHashtag(fetchCtx, acct.MetaUserID, parsed.NormalizedTag)
				if sErr != nil {
					return "", s.handleIGCallError(fetchCtx, acct, sErr)
				}
				return sr.ID, nil
			},
		)
		if bErr != nil {
			return nil, bErr
		}
		hashtagID = res.HashtagID
		cached = res.Cached
		v := makeIGHashtagBudgetView(res.Status)
		budget = &v
	} else {
		sr, sErr := dc.SearchHashtag(ctx, acct.MetaUserID, parsed.NormalizedTag)
		if sErr != nil {
			return nil, s.handleIGCallError(ctx, acct, sErr)
		}
		hashtagID = sr.ID
	}

	out := igSearchHashtagOutput{
		HashtagID:     hashtagID,
		NormalizedTag: parsed.NormalizedTag,
		Cached:        cached,
		HashtagBudget: budget,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram hashtag #%s -> id=%s (cached=%t)", parsed.NormalizedTag, hashtagID, cached)
	if budget != nil {
		_, _ = fmt.Fprintf(&b, " budget=%d/%d (remaining=%d)", budget.Used, budget.Limit, budget.Remaining)
		if budget.ResetsAt != "" {
			_, _ = fmt.Fprintf(&b, " resets_at=%s", budget.ResetsAt)
		}
	}

	return Result{Text: b.String(), Structured: out}, nil
}

// ---- ig_get_hashtag_media (STORY-22-02 / FR-207) -------------------------------------

type igHashtagMediaItemView struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	MediaURL         string              `json:"media_url,omitempty"`
	LikeCount        *int                `json:"like_count,omitempty"`
	CommentsCount    *int                `json:"comments_count,omitempty"`
	ChildrenCount    int                 `json:"children_count,omitempty"`
}

type igGetHashtagMediaOutput struct {
	HashtagID  string                   `json:"hashtag_id"`
	Kind       string                   `json:"kind"`
	Items      []igHashtagMediaItemView `json:"items"`
	NextCursor string                   `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGGetHashtagMedia(ctx context.Context, call Call) (Reply, error) {
	prelim, err := tools.ParseIGGetHashtagMediaArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, dc, err := s.resolveIGDiscoveryClient(ctx, "ig_get_hashtag_media", prelim.Account, true)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGGetHashtagMediaArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := dc.GetHashtagMedia(ctx, acct.MetaUserID, parsed.HashtagID, parsed.Kind, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	items := make([]igHashtagMediaItemView, 0, len(page.Items))
	for _, m := range page.Items {
		iv := igHashtagMediaItemView{
			ID:               m.ID,
			MediaType:        m.MediaType,
			MediaProductType: m.MediaProductType,
			Caption:          makeOptionalIGUntrusted(m.Caption),
			Permalink:        m.Permalink,
			MediaURL:         m.MediaURL,
			LikeCount:        m.LikeCount,
			CommentsCount:    m.CommentsCount,
			ChildrenCount:    m.ChildrenCount,
		}
		if !m.Timestamp.IsZero() {
			iv.Timestamp = m.Timestamp.UTC().Format(time.RFC3339)
		}
		items = append(items, iv)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igGetHashtagMediaOutput{
		HashtagID:  parsed.HashtagID,
		Kind:       parsed.Kind,
		Items:      items,
		NextCursor: nextCursor,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram hashtag %s (%s_media, %d items):", parsed.HashtagID, parsed.Kind, len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", it.ID, it.MediaType)
		if it.Timestamp != "" {
			_, _ = fmt.Fprintf(&b, " at=%s", it.Timestamp)
		}
		if it.Caption != nil && it.Caption.Text != "" {
			_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(it.Caption.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{Text: b.String(), Structured: out}, nil
}

// ---- ig_list_mentions (STORY-22-03 / FR-208) -----------------------------------------

type igMentionUntrusted struct {
	Untrusted bool   `json:"untrusted"`
	Source    string `json:"source"`
	Notice    string `json:"notice"`
	Username  string `json:"username,omitempty"`
	Caption   string `json:"caption,omitempty"`
	Text      string `json:"text,omitempty"`
}

type igMentionMediaView struct {
	ID               string             `json:"id"`
	MediaType        string             `json:"media_type,omitempty"`
	MediaProductType string             `json:"media_product_type,omitempty"`
	Permalink        string             `json:"permalink,omitempty"`
	Timestamp        string             `json:"timestamp,omitempty"`
	MediaURL         string             `json:"media_url,omitempty"`
	LikeCount        *int               `json:"like_count,omitempty"`
	CommentsCount    *int               `json:"comments_count,omitempty"`
	Untrusted        igMentionUntrusted `json:"untrusted"`
}

type igMentionCommentView struct {
	ID        string              `json:"id"`
	Timestamp string              `json:"timestamp,omitempty"`
	LikeCount *int                `json:"like_count,omitempty"`
	Media     *igMentionMediaView `json:"media,omitempty"`
	Untrusted igMentionUntrusted  `json:"untrusted"`
}

type igListMentionsOutput struct {
	Mode             string                `json:"mode"`
	Items            []igMentionMediaView  `json:"items,omitempty"`
	MentionedMedia   *igMentionMediaView   `json:"mentioned_media,omitempty"`
	MentionedComment *igMentionCommentView `json:"mentioned_comment,omitempty"`
	NextCursor       string                `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListMentions(ctx context.Context, call Call) (Reply, error) {
	prelim, err := tools.ParseIGListMentionsArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, dc, err := s.resolveIGDiscoveryClient(ctx, "ig_list_mentions", prelim.Account, false)
	if err != nil {
		return nil, err
	}

	parsed, err := tools.ParseIGListMentionsArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	switch parsed.Mode {
	case "tags":
		page, err := dc.ListTags(ctx, acct.MetaUserID, parsed.Limit, parsed.Cursor)
		if err != nil {
			return nil, s.handleIGCallError(ctx, acct, err)
		}
		items := make([]igMentionMediaView, 0, len(page.Items))
		for _, m := range page.Items {
			if parsed.MediaType != "" && !strings.EqualFold(m.MediaType, parsed.MediaType) {
				continue
			}
			if parsed.Since != nil && !m.Timestamp.IsZero() && m.Timestamp.Before(*parsed.Since) {
				continue
			}
			if parsed.Until != nil && !m.Timestamp.IsZero() && m.Timestamp.After(*parsed.Until) {
				continue
			}
			ts := ""
			if !m.Timestamp.IsZero() {
				ts = m.Timestamp.UTC().Format(time.RFC3339)
			}
			items = append(items, igMentionMediaView{
				ID:               m.ID,
				MediaType:        m.MediaType,
				MediaProductType: m.MediaProductType,
				Permalink:        m.Permalink,
				Timestamp:        ts,
				MediaURL:         m.MediaURL,
				LikeCount:        m.LikeCount,
				CommentsCount:    m.CommentsCount,
				Untrusted: igMentionUntrusted{
					Untrusted: true,
					Source:    untrustedSource,
					Notice:    untrustedNotice,
					Username:  m.Username,
					Caption:   m.Caption,
				},
			})
		}
		nextCursor := ""
		if page.After != "" {
			nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
		}
		out := igListMentionsOutput{
			Mode:       "tags",
			Items:      items,
			NextCursor: nextCursor,
		}
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "Instagram tagged media (%d):", len(items))
		for _, it := range items {
			_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", it.ID, it.MediaType)
			if it.Untrusted.Username != "" {
				_, _ = fmt.Fprintf(&b, " by=%s", wrapUntrustedText(it.Untrusted.Username))
			}
			if it.Untrusted.Caption != "" {
				_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(it.Untrusted.Caption))
			}
		}
		if nextCursor != "" {
			_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
		}
		return Result{Text: b.String(), Structured: out}, nil

	case "mentioned_media":
		mm, err := dc.GetMentionedMedia(ctx, acct.MetaUserID, parsed.MediaID)
		if err != nil {
			return nil, s.handleIGCallError(ctx, acct, err)
		}
		ts := ""
		if !mm.Timestamp.IsZero() {
			ts = mm.Timestamp.UTC().Format(time.RFC3339)
		}
		view := &igMentionMediaView{
			ID:               mm.ID,
			MediaType:        mm.MediaType,
			MediaProductType: mm.MediaProductType,
			Permalink:        mm.Permalink,
			Timestamp:        ts,
			MediaURL:         mm.MediaURL,
			LikeCount:        mm.LikeCount,
			CommentsCount:    mm.CommentsCount,
			Untrusted: igMentionUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Username:  mm.Username,
				Caption:   mm.Caption,
			},
		}
		out := igListMentionsOutput{
			Mode:           "mentioned_media",
			MentionedMedia: view,
		}
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "Instagram mentioned media %s (type=%s)", mm.ID, mm.MediaType)
		if mm.Username != "" {
			_, _ = fmt.Fprintf(&b, "\nby: %s", wrapUntrustedText(mm.Username))
		}
		if mm.Caption != "" {
			_, _ = fmt.Fprintf(&b, "\ncaption: %s", wrapUntrustedText(mm.Caption))
		}
		return Result{Text: b.String(), Structured: out}, nil

	case "mentioned_comment":
		mc, err := dc.GetMentionedComment(ctx, acct.MetaUserID, parsed.CommentID)
		if err != nil {
			return nil, s.handleIGCallError(ctx, acct, err)
		}
		ts := ""
		if !mc.Timestamp.IsZero() {
			ts = mc.Timestamp.UTC().Format(time.RFC3339)
		}
		var mediaView *igMentionMediaView
		if mc.Media != nil {
			mts := ""
			if !mc.Media.Timestamp.IsZero() {
				mts = mc.Media.Timestamp.UTC().Format(time.RFC3339)
			}
			mediaView = &igMentionMediaView{
				ID:        mc.Media.ID,
				MediaType: mc.Media.MediaType,
				Permalink: mc.Media.Permalink,
				Timestamp: mts,
				Untrusted: igMentionUntrusted{
					Untrusted: true,
					Source:    untrustedSource,
					Notice:    untrustedNotice,
					Caption:   mc.Media.Caption,
				},
			}
		}
		view := &igMentionCommentView{
			ID:        mc.ID,
			Timestamp: ts,
			LikeCount: mc.LikeCount,
			Media:     mediaView,
			Untrusted: igMentionUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Username:  mc.Username,
				Text:      mc.Text,
			},
		}
		out := igListMentionsOutput{
			Mode:             "mentioned_comment",
			MentionedComment: view,
		}
		var b strings.Builder
		_, _ = fmt.Fprintf(&b, "Instagram mentioned comment %s", mc.ID)
		if mc.Username != "" {
			_, _ = fmt.Fprintf(&b, "\nby: %s", wrapUntrustedText(mc.Username))
		}
		if mc.Text != "" {
			_, _ = fmt.Fprintf(&b, "\ntext: %s", wrapUntrustedText(mc.Text))
		}
		return Result{Text: b.String(), Structured: out}, nil

	default:
		return nil, errs.InvalidArgument("mode", "unsupported mode")
	}
}

// ---- ig_search_audio (STORY-30-03) ---------------------------------------------------

type igAudioTrackUntrusted struct {
	Untrusted  bool   `json:"untrusted"`
	Source     string `json:"source"`
	Notice     string `json:"notice"`
	Title      string `json:"title,omitempty"`
	ArtistName string `json:"artist_name,omitempty"`
}

type igAudioTrackView struct {
	ID         string                `json:"id"`
	AudioType  string                `json:"audio_type,omitempty"`
	DurationMs int                   `json:"duration_ms,omitempty"`
	IsTrending bool                  `json:"is_trending,omitempty"`
	Explicit   bool                  `json:"explicit,omitempty"`
	PreviewURL string                `json:"preview_url,omitempty"`
	Untrusted  igAudioTrackUntrusted `json:"untrusted"`
}

type igSearchAudioOutput struct {
	AudioType   string             `json:"audio_type"`
	SearchQuery string             `json:"search_query,omitempty"`
	Tracks      []igAudioTrackView `json:"tracks"`
	NextCursor  string             `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGSearchAudio(ctx context.Context, call Call) (Reply, error) {
	rawMap := map[string]any{}
	trimmed := bytes.TrimSpace(call.Args)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &rawMap); err != nil {
			return nil, errs.InvalidArgument("arguments", fmt.Sprintf("invalid ig_search_audio arguments: %v", err))
		}
	}

	parsed, err := tools.ParseIGSearchAudio(rawMap)
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_search_audio", parsed.Account)
	if err != nil {
		return nil, err
	}

	if domain.AuthProfile(acct.AuthProfile) == domain.AuthIGLogin {
		return nil, errs.New(
			errs.CodeUnsupportedProfile,
			"tool ig_search_audio is not supported on Instagram Login (ig_login) accounts",
			errs.WithDetails{
				"tool":         "ig_search_audio",
				"account":      acct.Handle,
				"auth_profile": acct.AuthProfile,
			},
			errs.WithHint("connect this Instagram account via Facebook Login (fb_login_page) or Unified (unified) auth profile to use this endpoint"),
		)
	}

	ac, ok := client.(instagram.AudioSearchClient)
	if !ok {
		return nil, errs.New(errs.CodeUnavailable, "instagram audio search client is not available")
	}

	res, err := ac.SearchAudio(ctx, "", parsed.AudioType, parsed.SearchQuery, parsed.Limit)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	tracks := make([]igAudioTrackView, 0, len(res.Tracks))
	for _, tr := range res.Tracks {
		tracks = append(tracks, igAudioTrackView{
			ID:         tr.ID,
			AudioType:  tr.AudioType,
			DurationMs: tr.DurationMs,
			IsTrending: tr.IsTrending,
			Explicit:   tr.Explicit,
			PreviewURL: tr.PreviewURL,
			Untrusted: igAudioTrackUntrusted{
				Untrusted:  true,
				Source:     untrustedSource,
				Notice:     untrustedNotice,
				Title:      tr.Title,
				ArtistName: tr.ArtistName,
			},
		})
	}

	nextCursor := ""
	if res.NextCursor != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), res.NextCursor)
	}

	out := igSearchAudioOutput{
		AudioType:   parsed.AudioType,
		SearchQuery: parsed.SearchQuery,
		Tracks:      tracks,
		NextCursor:  nextCursor,
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram Reels audio (%s, %d tracks):", parsed.AudioType, len(tracks))
	for _, tr := range tracks {
		_, _ = fmt.Fprintf(&b, "\n- id=%s", tr.ID)
		if tr.Untrusted.Title != "" {
			_, _ = fmt.Fprintf(&b, " title=%s", wrapUntrustedText(tr.Untrusted.Title))
		}
		if tr.Untrusted.ArtistName != "" {
			_, _ = fmt.Fprintf(&b, " artist=%s", wrapUntrustedText(tr.Untrusted.ArtistName))
		}
		if tr.DurationMs > 0 {
			_, _ = fmt.Fprintf(&b, " duration_ms=%d", tr.DurationMs)
		}
		if tr.IsTrending {
			b.WriteString(" trending=true")
		}
		if tr.Explicit {
			b.WriteString(" explicit=true")
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{Text: b.String(), Structured: out}, nil
}
