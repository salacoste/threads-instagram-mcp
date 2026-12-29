package metafake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	igHostInstagram = "graph.instagram.com"
	igHostFacebook  = "graph.facebook.com"
	igMaxCarousel   = 20
)

var igHandlers = map[string]handler{
	"ig_me":                        handleIGMe,
	"ig_assigned_accounts":         handleIGAssignedAccounts,
	"ig_fb_pages":                  handleIGFBAccounts,
	"ig_page_account":              handleIGPageAccount,
	"ig_oauth_access_token":        handleIGOAuthAccessToken,
	"ig_refresh_access_token":      handleIGRefreshAccessToken,
	"ig_debug_token":               handleIGDebugToken,
	"ig_media_list":                handleIGMediaList,
	"ig_media_create":              handleIGMediaCreate,
	"ig_container_status":          handleIGContainerStatus,
	"ig_media_publish":             handleIGMediaPublish,
	"ig_publishing_limit":          handleIGPublishingLimit,
	"ig_media_get":                 handleIGMediaGet,
	"ig_media_delete":              handleIGMediaDelete,
	"ig_media_toggle_comments":     handleIGMediaToggleComments,
	"ig_business_discovery":        handleIGBusinessDiscovery,
	"ig_hashtag_search":            handleIGHashtagSearch,
	"ig_hashtag_media":             handleIGHashtagMedia,
	"ig_mentions_tags":             handleIGMentionsTags,
	"ig_mentioned_media":           handleIGMentionedMedia,
	"ig_mentioned_comment":         handleIGMentionedComment,
	"ig_collab_invites_list":       handleIGCollabInvitesList,
	"ig_collab_invites_respond":    handleIGCollabInvitesRespond,
	EndpointIGCommentsList:         handleIGCommentsList,
	EndpointIGCommentCreate:        handleIGCommentCreate,
	"ig_comment_get":               handleIGCommentGet,
	"ig_comment_replies_list":      handleIGCommentRepliesList,
	EndpointIGCommentRepliesCreate: handleIGCommentRepliesCreate,
	EndpointIGCommentHide:          handleIGCommentHide,
	EndpointIGCommentDelete:        handleIGCommentDelete,
	EndpointIGRupload:              handleIGRupload,
	EndpointIGInsights:             handleIGInsights,
	EndpointIGDMConversations:      handleIGDMConversations,
	EndpointIGDMThread:             handleIGDMThread,
	EndpointIGDMSend:               handleIGDMSend,
	EndpointIGMessengerProfile:     handleIGMessengerProfile,
	EndpointIGAudioSearch:          handleIGAudioSearch,
	EndpointIGStoriesList:          handleIGStoriesList,
}

func requestHost(r *http.Request) string {
	h := r.Host
	if h == "" && r.URL != nil {
		h = r.URL.Host
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSpace(h))
}

func (c *core) isIGRequest(host string, parts []string, method, tokVal string, query url.Values) bool {
	if len(parts) == 1 {
		if parts[0] == "instagram_oembed" || parts[0] == "ads_archive" {
			return true
		}
		if parts[0] == "oembed" {
			return false
		}
	}
	if host == igHostInstagram || host == igHostFacebook {
		return true
	}
	if tok := c.tokens[tokVal]; tok != nil && tok.isIG {
		return true
	}
	if len(parts) >= 2 && parts[0] == "ig-api-upload" {
		return true
	}
	if len(parts) == 2 {
		switch parts[1] {
		case "assigned_instagram_accounts", "accounts", "media", "media_publish", "content_publishing_limit", "comments", "conversations", "messages", "messenger_profile", "top_media", "recent_media", "tags", "collaboration_invites", "stories":
			return true
		case "insights":
			if c.igAccounts[parts[0]] != nil || c.igMedia[parts[0]] != nil {
				return true
			}
		case "replies":
			if c.igComments[parts[0]] != nil {
				return true
			}
		case "access_token":
			if parts[0] == "oauth" && len(c.igAccountOrder) > 0 && len(c.accountOrder) == 0 {
				return true
			}
		}
	}
	if len(parts) == 1 {
		if parts[0] == "ig_hashtag_search" || parts[0] == "ig_audio" {
			return true
		}
		if c.igComments[parts[0]] != nil || c.igConversations[parts[0]] != nil || c.igMedia[parts[0]] != nil {
			return true
		}
		if method == http.MethodGet && (c.igContainers[parts[0]] != nil || c.igAccounts[parts[0]] != nil || c.igPages[parts[0]] != nil) {
			return true
		}
		if method == http.MethodGet {
			fields := query.Get("fields")
			if strings.Contains(fields, "messages") ||
				strings.Contains(fields, "business_discovery") ||
				strings.Contains(fields, "mentioned_media") ||
				strings.Contains(fields, "mentioned_comment") {
				return true
			}
		}
		if method == http.MethodPost && query.Get("comment_enabled") != "" {
			return true
		}
	}
	return false
}

func (c *core) routeIG(x *exchange) string {
	p, m := x.parts, x.method
	switch len(p) {
	case 1:
		switch {
		case p[0] == "ig_hashtag_search" && m == http.MethodGet:
			return "ig_hashtag_search"
		case p[0] == "ig_audio" && m == http.MethodGet:
			return EndpointIGAudioSearch
		case p[0] == "instagram_oembed" && m == http.MethodGet:
			return EndpointIGOEmbed
		case p[0] == "ads_archive" && m == http.MethodGet:
			return EndpointAdLibraryArchive
		case p[0] == "me" && m == http.MethodGet:
			if ep := routeIGFieldExpansion(x.params.Get("fields")); ep != "" {
				return ep
			}
			return "ig_me"
		case p[0] == "refresh_access_token" && m == http.MethodGet:
			return "ig_refresh_access_token"
		case p[0] == "access_token" && m == http.MethodGet:
			return "ig_oauth_access_token"
		case p[0] == "debug_token" && m == http.MethodGet:
			return "ig_debug_token"
		case m == http.MethodGet:
			if c.igContainers[p[0]] != nil {
				return "ig_container_status"
			}
			if c.igPages[p[0]] != nil {
				return "ig_page_account"
			}
			if c.igAccounts[p[0]] != nil {
				if ep := routeIGFieldExpansion(x.params.Get("fields")); ep != "" {
					return ep
				}
				return "ig_me"
			}
			if c.igMedia[p[0]] != nil {
				return "ig_media_get"
			}
			if c.igConversations[p[0]] != nil || strings.Contains(x.params.Get("fields"), "messages") {
				return EndpointIGDMThread
			}
			if ep := routeIGFieldExpansion(x.params.Get("fields")); ep != "" {
				return ep
			}
			return "ig_comment_get"
		case m == http.MethodPost:
			if x.params.Get("comment_enabled") != "" || (c.igMedia[p[0]] != nil && c.igComments[p[0]] == nil) {
				return "ig_media_toggle_comments"
			}
			return EndpointIGCommentHide
		case m == http.MethodDelete:
			if c.igMedia[p[0]] != nil && c.igComments[p[0]] == nil {
				return "ig_media_delete"
			}
			return EndpointIGCommentDelete
		}
	case 2:
		switch {
		case p[0] == "oauth" && p[1] == "access_token" && (m == http.MethodGet || m == http.MethodPost):
			return "ig_oauth_access_token"
		case p[0] == "me" && p[1] == "assigned_instagram_accounts" && m == http.MethodGet:
			return "ig_assigned_accounts"
		case p[0] == "me" && p[1] == "accounts" && m == http.MethodGet:
			return "ig_fb_pages"
		case p[1] == "media" && m == http.MethodGet:
			return "ig_media_list"
		case p[1] == "stories" && m == http.MethodGet:
			return EndpointIGStoriesList
		case p[1] == "media" && m == http.MethodPost:
			return "ig_media_create"
		case p[1] == "media_publish" && m == http.MethodPost:
			return "ig_media_publish"
		case p[1] == "content_publishing_limit" && m == http.MethodGet:
			return "ig_publishing_limit"
		case p[1] == "comments" && m == http.MethodGet:
			return EndpointIGCommentsList
		case p[1] == "comments" && m == http.MethodPost:
			return EndpointIGCommentCreate
		case p[0] == "ig-api-upload" && m == http.MethodPost:
			return EndpointIGRupload
		case p[1] == "replies" && m == http.MethodGet:
			return "ig_comment_replies_list"
		case p[1] == "replies" && m == http.MethodPost:
			return EndpointIGCommentRepliesCreate
		case p[1] == "insights" && m == http.MethodGet:
			return EndpointIGInsights
		case p[1] == "conversations" && m == http.MethodGet:
			return EndpointIGDMConversations
		case p[1] == "messages" && m == http.MethodPost:
			return EndpointIGDMSend
		case p[1] == "messenger_profile" && (m == http.MethodPost || m == http.MethodDelete):
			return EndpointIGMessengerProfile
		case (p[1] == "top_media" || p[1] == "recent_media") && m == http.MethodGet:
			return "ig_hashtag_media"
		case p[1] == "tags" && m == http.MethodGet:
			return "ig_mentions_tags"
		case p[1] == "collaboration_invites" && m == http.MethodGet:
			return "ig_collab_invites_list"
		case p[1] == "collaboration_invites" && m == http.MethodPost:
			return "ig_collab_invites_respond"
		}
	case 3:
		if p[0] == "ig-api-upload" && m == http.MethodPost {
			return EndpointIGRupload
		}
	}
	return "unknown"
}

func (c *core) dispatchIG(x *exchange, endpoint, tokenValue string, perr error) response {
	if perr != nil {
		return x.fail("error_invalid_param")
	}
	if endpoint != "ig_oauth_access_token" && endpoint != EndpointAdLibraryArchive {
		tok := c.tokens[tokenValue]
		if tok == nil && endpoint == "ig_debug_token" && x.params.Get("input_token") != "" {
			tok = c.tokens[x.params.Get("input_token")]
		}
		if tok == nil || (!tok.isIG && endpoint != EndpointIGOEmbed) {
			return x.fail("error_token_expired")
		}
		x.tok, x.tokenValue = tok, tokenValue
		x.igAcct = c.igAccounts[tok.acct]
		if x.igAcct == nil && endpoint != EndpointIGOEmbed {
			return x.fail("error_token_expired")
		}
		// Enforce host vs profile routing when called against graph.instagram.com or graph.facebook.com.
		if x.host == igHostInstagram && tok.igProfile != IGProfileIGLogin {
			return x.fail("ig/errors/oauth_wrong_host_190")
		}
		if x.host == igHostFacebook && tok.igProfile == IGProfileIGLogin {
			return x.fail("ig/errors/oauth_wrong_host_190")
		}
		if endpoint != "ig_refresh_access_token" && endpoint != "ig_debug_token" && (tok.expired || !x.now.Before(tok.expiresAt)) {
			return x.fail("error_token_expired")
		}
	} else if endpoint == EndpointAdLibraryArchive {
		if strings.TrimSpace(tokenValue) == "" || tokenValue == "INVALID_AD_LIBRARY_TOKEN" {
			return x.fail("error_token_expired")
		}
		x.tokenValue = tokenValue
	}
	h := igHandlers[endpoint]
	if h == nil {
		return x.fail("error_invalid_param")
	}
	c.endpointSeq[endpoint]++
	acctID := ""
	if x.igAcct != nil {
		acctID = x.igAcct.IGUserID
	}
	req := Request{
		Endpoint: endpoint,
		Account:  acctID,
		Query:    cloneValues(x.query),
		Form:     cloneValues(x.form),
		Seq:      c.endpointSeq[endpoint],
	}
	if f := c.takeFault(endpoint, req); f != nil {
		if f.OnRequest != nil {
			c.mu.Unlock()
			f.OnRequest(req)
			c.mu.Lock()
		}
		if f.Kind == "" {
			return h(x)
		}
		x.fault = f
		kind := "fault:" + string(f.Kind)
		switch f.Kind {
		case Status5xx:
			r := x.fail("error_internal")
			x.outcome = kind
			return r
		case RateLimit:
			r := x.rateLimited(f.Code, f.Subcode)
			x.outcome = kind
			return r
		case TokenExpired:
			if x.tok != nil {
				x.tok.expired = true
			}
			r := x.fail("error_token_expired")
			x.outcome = kind
			return r
		case AccountIneligible:
			r := x.fail("ig/errors/personal_account_error_10")
			x.outcome = kind
			return r
		case Timeout:
			if f.Commit {
				_ = h(x)
			}
			x.outcome = kind
			return response{act: actTimeout}
		case DropAfterCommit:
			r := h(x)
			r.act = actDrop
			x.outcome = kind
			return r
		case ContainerStuck:
			if endpoint == "ig_media_create" || endpoint == "ig_container_status" {
				r := h(x)
				if x.outcome == "ok" || strings.HasPrefix(x.outcome, "fetch: skipped") {
					x.outcome = kind
				}
				return r
			}
			r := x.fail("error_container_not_ready")
			x.outcome = kind
			return r
		case ContainerError:
			if endpoint == "ig_media_create" || endpoint == "ig_container_status" {
				r := h(x)
				if x.outcome == "ok" || strings.HasPrefix(x.outcome, "fetch: skipped") {
					x.outcome = kind
				}
				return r
			}
			msg := f.Message
			if msg == "" {
				msg = "Container processing failed"
			}
			r := x.failGraph(http.StatusBadRequest, 100, 2207026, msg)
			x.outcome = kind
			return r
		case GraphError:
			msg := f.Message
			if msg == "" {
				msg = "Graph API error"
			}
			code := f.Code
			if code == 0 {
				code = 100
			}
			r := x.failGraph(http.StatusBadRequest, code, f.Subcode, msg)
			x.outcome = kind
			return r
		default:
			r := h(x)
			if x.outcome == "ok" || strings.HasPrefix(x.outcome, "fetch: skipped") {
				x.outcome = kind
			}
			return r
		}
	}
	return h(x)
}

func (x *exchange) igUser() (*igAccount, bool) {
	if x.igAcct == nil {
		return nil, false
	}
	if seg := x.parts[0]; seg == "me" || seg == x.igAcct.IGUserID {
		return x.igAcct, true
	}
	return nil, false
}

func (x *exchange) igHasAnyScope(scopes ...string) bool {
	if x.tok == nil || x.igAcct == nil {
		return false
	}
	eff := x.tok.scopes
	if eff == nil {
		eff = x.igAcct.Scopes
	}
	for _, want := range scopes {
		if slices.Contains(eff, want) {
			return true
		}
	}
	return false
}

// handleIGMe serves GET /{v}/me and GET /{v}/{ig-user-id}.
func handleIGMe(x *exchange) response {
	a := x.igAcct
	if x.parts[0] != "me" {
		if a = x.c.igAccounts[x.parts[0]]; a == nil {
			return x.fail("error_invalid_param")
		}
	}
	if strings.EqualFold(a.AccountType, "PERSONAL") {
		return x.fail("ig/errors/personal_account_error_10")
	}
	mediaCount := 0
	for _, id := range x.c.igMediaOrder {
		if m := x.c.igMedia[id]; m != nil && m.acct == a.IGUserID {
			mediaCount++
		}
	}
	body := x.tmpl("ig/me_professional")
	set(body, "id", a.IGUserID)
	set(body, "username", a.Username)
	set(body, "name", a.Name)
	set(body, "account_type", a.AccountType)
	set(body, "followers_count", a.FollowersCount)
	set(body, "media_count", mediaCount)
	return x.ok(body)
}

// handleIGAssignedAccounts serves GET /{v}/me/assigned_instagram_accounts (unified profile).
func handleIGAssignedAccounts(x *exchange) response {
	if x.igAcct.Profile != IGProfileUnified {
		return x.fail("ig/errors/oauth_wrong_host_190")
	}
	body := x.tmpl("ig/unified/assigned_instagram_accounts")
	itemTmpl := firstItem(body)
	data := []any{}
	for _, id := range x.c.igAccountOrder {
		a := x.c.igAccounts[id]
		if a == nil || a.Profile != IGProfileUnified {
			continue
		}
		row := cloneMap(itemTmpl)
		set(row, "id", a.IGUserID)
		set(row, "username", a.Username)
		set(row, "name", a.Name)
		set(row, "account_type", a.AccountType)
		data = append(data, row)
	}
	body["data"] = data
	return x.ok(body)
}

// handleIGFBAccounts serves GET /{v}/me/accounts (fb_login_page profile).
func handleIGFBAccounts(x *exchange) response {
	body := x.tmpl("ig/fb_login_page/me_accounts_pages")
	itemTmpl := firstItem(body)
	data := []any{}
	addPage := func(p *IGPageLink) {
		if p == nil {
			return
		}
		row := cloneMap(itemTmpl)
		set(row, "id", p.PageID)
		set(row, "name", p.PageName)
		set(row, "access_token", p.PageToken)
		data = append(data, row)
	}
	if x.igAcct.PageID != "" {
		addPage(x.c.igPages[x.igAcct.PageID])
	}
	for _, ep := range x.igAcct.ExtraPages {
		addPage(x.c.igPages[ep.PageID])
	}
	body["data"] = data
	return x.ok(body)
}

// handleIGPageAccount serves GET /{v}/{page-id}?fields=instagram_business_account.
func handleIGPageAccount(x *exchange) response {
	page := x.c.igPages[x.parts[0]]
	if page == nil {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("ig/fb_login_page/page_instagram_business_account")
	set(body, "id", page.PageID)
	if iba := obj(body, "instagram_business_account"); iba != nil {
		set(iba, "id", page.IGUserID)
	}
	return x.ok(body)
}

// handleIGOAuthAccessToken serves GET/POST /{v}/oauth/access_token and GET /access_token.
func handleIGOAuthAccessToken(x *exchange) response {
	x.c.nToken++
	longVal := fmt.Sprintf("FAKE_IG_TOK_LONG_%04d", x.c.nToken)

	var acctID string
	var profile IGProfile
	var scopes []string

	if tokVal := x.params.Get("fb_exchange_token"); tokVal != "" {
		if prev := x.c.tokens[tokVal]; prev != nil && prev.isIG {
			acctID, profile, scopes = prev.acct, prev.igProfile, append([]string(nil), prev.scopes...)
		}
	}
	if acctID == "" && x.tok != nil && x.tok.isIG {
		acctID, profile, scopes = x.tok.acct, x.tok.igProfile, append([]string(nil), x.tok.scopes...)
	}
	if acctID == "" && x.params.Get("access_token") != "" {
		if prev := x.c.tokens[x.params.Get("access_token")]; prev != nil && prev.isIG {
			acctID, profile, scopes = prev.acct, prev.igProfile, append([]string(nil), prev.scopes...)
		}
	}
	if acctID == "" && len(x.c.igAccountOrder) > 0 {
		a := x.c.igAccounts[x.c.igAccountOrder[0]]
		acctID, profile, scopes = a.IGUserID, a.Profile, append([]string(nil), a.Scopes...)
	}
	if acctID != "" {
		x.c.tokens[longVal] = &token{
			acct:           acctID,
			scopes:         scopes,
			expiresAt:      x.now.Add(x.c.tokenLifetime()),
			grantExpiresAt: x.now.Add(90 * 24 * time.Hour),
			isIG:           true,
			igProfile:      profile,
		}
	}
	body := x.tmpl("ig/ig_login/token_exchange")
	set(body, "access_token", longVal)
	set(body, "expires_in", int64(x.c.tokenLifetime().Seconds()))
	return x.ok(body)
}

// handleIGRefreshAccessToken serves GET /refresh_access_token for IG tokens.
func handleIGRefreshAccessToken(x *exchange) response {
	x.tok.expired = false
	x.tok.expiresAt = x.now.Add(x.c.tokenLifetime())
	body := x.tmpl("ig/ig_login/refresh_access_token")
	set(body, "access_token", x.tokenValue)
	set(body, "expires_in", int64(x.c.tokenLifetime().Seconds()))
	return x.ok(body)
}

// handleIGDebugToken serves GET /{v}/debug_token for IG tokens.
func handleIGDebugToken(x *exchange) response {
	inputVal := x.params.Get("input_token")
	if inputVal == "" {
		inputVal = x.tokenValue
	}
	target := x.c.tokens[inputVal]
	if target == nil || !target.isIG {
		return x.fail("error_token_expired")
	}
	acct := x.c.igAccounts[target.acct]
	if acct == nil {
		return x.fail("error_token_expired")
	}
	x.igAcct = acct

	body := x.tmpl("ig/unified/debug_token_suat")
	data := obj(body, "data")
	if data != nil {
		set(data, "user_id", acct.IGUserID)
		set(data, "is_valid", !target.expired && x.now.Before(target.expiresAt))
		if acct.Profile == IGProfileUnified {
			set(data, "type", "SYSTEM_USER")
			set(data, "expires_at", 0)
			set(data, "data_access_expires_at", 0)
		} else {
			set(data, "type", "USER")
			set(data, "expires_at", target.expiresAt.Unix())
			set(data, "data_access_expires_at", target.grantExpiresAt.Unix())
		}
		scopes := target.scopes
		if scopes == nil {
			scopes = acct.Scopes
		}
		outScopes := make([]any, len(scopes))
		for i, s := range scopes {
			outScopes[i] = s
		}
		set(data, "scopes", outScopes)
	}
	return x.ok(body)
}

// handleIGMediaList serves GET /{v}/{ig-user-id}/media?fields=...&limit=&after=.
func handleIGStoriesList(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	var items []*igMedia
	for i := len(x.c.igMediaOrder) - 1; i >= 0; i-- {
		m := x.c.igMedia[x.c.igMediaOrder[i]]
		if m != nil && !m.deleted && m.acct == a.IGUserID && strings.EqualFold(m.MediaProductType, "STORIES") {
			items = append(items, m)
		}
	}
	if after := x.params.Get("after"); after != "" {
		if idx := slices.IndexFunc(items, func(m *igMedia) bool { return m.ID == after }); idx >= 0 {
			items = items[idx+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(x.params.Get("limit")); err == nil && n > 0 {
		limit = min(n, 50)
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	data := make([]any, 0, len(items))
	for _, m := range items {
		row := map[string]any{
			"id":                 m.ID,
			"media_type":         m.MediaType,
			"media_product_type": "STORIES",
			"timestamp":          m.PublishedAt.Format(timestampLayout),
		}
		if m.MediaURL != "" {
			row["media_url"] = m.MediaURL
		}
		if m.ThumbnailURL != "" {
			row["thumbnail_url"] = m.ThumbnailURL
		}
		if m.Permalink != "" {
			row["permalink"] = m.Permalink
		}
		if m.Caption != "" {
			row["caption"] = m.Caption
		}
		data = append(data, row)
	}

	body := map[string]any{"data": data}
	if len(items) > 0 {
		paging := map[string]any{
			"cursors": map[string]any{
				"before": items[0].ID,
				"after":  items[len(items)-1].ID,
			},
		}
		if hasMore {
			host := igHostFacebook
			if a.Profile == IGProfileIGLogin {
				host = igHostInstagram
			}
			paging["next"] = fmt.Sprintf("https://%s/%s/%s/stories?limit=%d&after=%s",
				host, a.APIVersion, a.IGUserID, limit, items[len(items)-1].ID)
		}
		body["paging"] = paging
	}
	return x.ok(body)
}

func handleIGMediaList(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	var items []*igMedia
	for i := len(x.c.igMediaOrder) - 1; i >= 0; i-- {
		m := x.c.igMedia[x.c.igMediaOrder[i]]
		if m != nil && !m.deleted && m.acct == a.IGUserID {
			items = append(items, m)
		}
	}
	if after := x.params.Get("after"); after != "" {
		if idx := slices.IndexFunc(items, func(m *igMedia) bool { return m.ID == after }); idx >= 0 {
			items = items[idx+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(x.params.Get("limit")); err == nil && n > 0 {
		limit = min(n, maxListLimit)
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	tmplName := "ig/media_list_page2"
	if hasMore {
		tmplName = "ig/media_list_page1"
	}
	body := x.tmpl(tmplName)
	itemTmpl := firstItem(body)
	data := make([]any, 0, len(items))
	for _, m := range items {
		row := cloneMap(itemTmpl)
		set(row, "id", m.ID)
		set(row, "media_type", m.MediaType)
		set(row, "media_product_type", m.MediaProductType)
		set(row, "permalink", m.Permalink)
		set(row, "timestamp", m.PublishedAt.Format(timestampLayout))
		if m.Caption == "" {
			delete(row, "caption")
		} else {
			set(row, "caption", m.Caption)
		}
		if m.MediaURL == "" {
			delete(row, "media_url")
		} else {
			set(row, "media_url", m.MediaURL)
		}
		if m.ThumbnailURL == "" {
			delete(row, "thumbnail_url")
		} else {
			set(row, "thumbnail_url", m.ThumbnailURL)
		}
		data = append(data, row)
	}
	body["data"] = data

	if paging := obj(body, "paging"); paging != nil {
		if len(items) == 0 {
			delete(body, "paging")
		} else {
			if cur := obj(paging, "cursors"); cur != nil {
				set(cur, "before", items[0].ID)
				if hasMore {
					set(cur, "after", items[len(items)-1].ID)
				} else {
					set(cur, "after", items[len(items)-1].ID)
				}
			}
			if hasMore {
				host := igHostFacebook
				if a.Profile == IGProfileIGLogin {
					host = igHostInstagram
				}
				nextURL := fmt.Sprintf("https://%s/%s/%s/media?limit=%d&after=%s",
					host, a.APIVersion, a.IGUserID, limit, items[len(items)-1].ID)
				set(paging, "next", nextURL)
			} else {
				delete(paging, "next")
			}
		}
	}
	return x.ok(body)
}

// handleIGMediaCreate serves POST /{v}/{ig-user-id}/media.
func handleIGMediaCreate(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if !x.igHasAnyScope("instagram_content_publish", "instagram_business_content_publish") {
		return x.fail("missing_permission")
	}

	p := x.params
	mediaType := strings.ToUpper(strings.TrimSpace(p.Get("media_type")))
	imageURL := p.Get("image_url")
	videoURL := p.Get("video_url")
	isItem := p.Get("is_carousel_item") == "true"

	if mediaType == "" {
		if videoURL != "" {
			mediaType = "VIDEO"
		} else if imageURL != "" {
			mediaType = "IMAGE"
		}
	}

	ct := &igContainer{
		acct:        a.IGUserID,
		mediaType:   mediaType,
		imageURL:    imageURL,
		videoURL:    videoURL,
		coverURL:    p.Get("cover_url"),
		caption:     p.Get("caption"),
		altText:     p.Get("alt_text"),
		shareToFeed: p.Get("share_to_feed") == "true",
		isItem:      isItem,
		readyAfter:  containerReadyAfter,
	}

	isResumable := strings.EqualFold(strings.TrimSpace(p.Get("upload_type")), "resumable")
	switch mediaType {
	case "IMAGE":
		if imageURL == "" {
			return x.fail("error_invalid_param")
		}
	case "VIDEO", "REELS":
		if videoURL == "" && !isResumable {
			return x.fail("error_invalid_param")
		}
		ct.readyAfter = a.VideoProcessing
	case "STORIES":
		if imageURL == "" && videoURL == "" && !isResumable {
			return x.fail("error_invalid_param")
		}
		if ct.caption != "" {
			return x.fail("ig/errors/stories_caption")
		}
		if videoURL != "" || isResumable {
			ct.readyAfter = a.VideoProcessing
		}
	case "CAROUSEL":
		for _, id := range strings.Split(p.Get("children"), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ct.children = append(ct.children, id)
			}
		}
		if len(ct.children) > igMaxCarousel {
			return x.fail("ig/errors/carousel_21_children")
		}
		if len(ct.children) < 2 {
			return x.fail("error_invalid_param")
		}
		for _, id := range ct.children {
			if child := x.c.igContainers[id]; child == nil || child.acct != a.IGUserID || !child.isItem {
				return x.fail("error_invalid_param")
			}
		}
	default:
		return x.fail("error_invalid_param")
	}

	switch {
	case x.fault != nil && x.fault.Kind == ContainerError:
		ct.errMessage = x.fault.Message
	case x.fault != nil && x.fault.Kind == ContainerStuck:
		ct.stuck = true
	}

	// Media fetch / PNG rejection for image_url.
	if imageURL != "" && ct.errMessage == "" {
		if x.server || isLocalMediaURL(imageURL) {
			x.c.mu.Unlock()
			tag := x.c.fetchIGMedia(x.ctx, "IMAGE", imageURL)
			x.c.mu.Lock()
			if tag == "png" {
				return x.fail("ig/errors/image_png_rejected")
			}
			if tag != "" {
				x.outcome = "fetch: " + tag
				ct.errMessage = "Error: media download failed (" + tag + ")"
			}
		} else {
			x.outcome = "fetch: skipped"
		}
	} else if videoURL != "" && ct.errMessage == "" {
		if x.server {
			x.c.mu.Unlock()
			tag := x.c.fetchIGMedia(x.ctx, "VIDEO", videoURL)
			x.c.mu.Lock()
			if tag != "" {
				x.outcome = "fetch: " + tag
				ct.errMessage = "Error: media download failed (" + tag + ")"
			}
		} else {
			x.outcome = "fetch: skipped"
		}
	}

	x.c.nIGContainer++
	ct.id = fmt.Sprintf("1799%013d", x.c.nIGContainer)
	ct.createdAt = x.now
	x.c.igContainers[ct.id] = ct
	x.c.igContainerOrder = append(x.c.igContainerOrder, ct.id)

	tmplName := "ig/container_create_image"
	switch {
	case isItem:
		tmplName = "ig/carousel_child_container"
	case mediaType == "CAROUSEL":
		tmplName = "ig/carousel_parent_container"
	case mediaType == "REELS":
		if ct.shareToFeed {
			tmplName = "ig/publish_video_as_reels"
		} else {
			tmplName = "ig/reels_container_create"
		}
	case mediaType == "STORIES":
		tmplName = "ig/stories_container_create"
	case mediaType == "VIDEO":
		tmplName = "ig/publish_video_as_reels"
	}

	body := x.tmpl(tmplName)
	set(body, "id", ct.id)
	return x.ok(body)
}

func isLocalMediaURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// fetchIGMedia GETs a media URL for Instagram. For IMAGE, only JPEG is accepted; PNG returns "png".
func (c *core) fetchIGMedia(ctx context.Context, mediaType, rawURL string) string {
	client := c.mediaClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "invalid_url"
	}
	resp, err := client.Do(req)
	if err != nil {
		return "error"
	}
	defer resp.Body.Close()

	head := make([]byte, 512)
	n, _ := io.ReadFull(resp.Body, head)
	head = head[:n]
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<20))

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "redirect"
	case resp.StatusCode != http.StatusOK:
		return "status_" + strconv.Itoa(resp.StatusCode)
	}

	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	sniffed := http.DetectContentType(head)
	if mediaType == "IMAGE" {
		if mt == "image/png" || sniffed == "image/png" || bytes.HasPrefix(head, pngSignature) {
			return "png"
		}
		if mt != "image/jpeg" && sniffed != "image/jpeg" {
			return "content_type"
		}
		return ""
	}
	if mediaType == "VIDEO" {
		allowed := []string{"video/mp4", "video/quicktime"}
		if !slices.Contains(allowed, mt) {
			return "content_type"
		}
	}
	return ""
}

// handleIGContainerStatus serves GET /{v}/{container-id}?fields=id,status_code,status.
func handleIGContainerStatus(x *exchange) response {
	ct := x.c.igContainers[x.parts[0]]
	if ct == nil || ct.acct != x.igAcct.IGUserID {
		return x.fail("error_invalid_param")
	}

	// Transient fault injection on ig_container_status (e.g. Times: 1 then success).
	if x.fault != nil && ct.mediaID == "" {
		switch x.fault.Kind {
		case ContainerStuck:
			body := x.tmpl("ig/container_status_in_progress")
			set(body, "id", ct.id)
			set(body, "status_code", statusInProgress)
			set(body, "status", "In Progress")
			return x.ok(body)
		case ContainerError:
			body := x.tmpl("ig/container_status_error")
			set(body, "id", ct.id)
			set(body, "status_code", statusError)
			msg := x.fault.Message
			if msg == "" {
				msg = "Error: container processing failed"
			}
			set(body, "status", msg)
			return x.ok(body)
		}
	}

	st := ct.status(x.now)
	var tmplName, label string
	switch st {
	case statusInProgress:
		tmplName, label = "ig/container_status_in_progress", "In Progress"
	case statusFinished:
		tmplName, label = "ig/container_status_finished", "Finished"
	case statusPublished:
		tmplName, label = "ig/container_status_published", "Published"
	case statusExpired:
		tmplName, label = "ig/container_status_expired", "Expired"
	default:
		tmplName, label = "ig/container_status_error", ct.errMessage
		if label == "" {
			label = "Error: media download failed"
		}
	}
	body := x.tmpl(tmplName)
	set(body, "id", ct.id)
	set(body, "status_code", st)
	set(body, "status", label)
	return x.ok(body)
}

// handleIGMediaPublish serves POST /{v}/{ig-user-id}/media_publish?creation_id=X.
// Realistic Meta behaviour: NOT idempotent; repeating an already-published creation_id returns 400 code 100 subcode 2207027.
func handleIGMediaPublish(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if !x.igHasAnyScope("instagram_content_publish", "instagram_business_content_publish") {
		return x.fail("missing_permission")
	}
	ct := x.c.igContainers[x.params.Get("creation_id")]
	if ct == nil || ct.acct != a.IGUserID || ct.isItem {
		return x.fail("error_invalid_param")
	}
	if ct.mediaID != "" {
		return x.fail("ig/media_publish_repeat_same_creation_id")
	}
	if ct.status(x.now) != statusFinished {
		return x.fail("error_container_not_ready")
	}

	x.c.nIGMedia++
	id := fmt.Sprintf("1809%013d", x.c.nIGMedia)
	code := fmt.Sprintf("MFIG%05d", x.c.nIGMedia)

	mediaType := ct.mediaType
	productType := "FEED"
	permalink := "https://www.instagram.com/p/" + code + "/"
	switch ct.mediaType {
	case "CAROUSEL":
		mediaType = "CAROUSEL_ALBUM"
	case "REELS":
		mediaType = "VIDEO"
		productType = "REELS"
		permalink = "https://www.instagram.com/reel/" + code + "/"
	case "STORIES":
		if ct.videoURL != "" {
			mediaType = "VIDEO"
		} else {
			mediaType = "IMAGE"
		}
		productType = "STORY"
		permalink = "https://www.instagram.com/stories/" + a.Username + "/" + id + "/"
	case "VIDEO":
		mediaType = "VIDEO"
		productType = "REELS"
		permalink = "https://www.instagram.com/reel/" + code + "/"
	}

	mediaURL := ct.imageURL
	if mediaURL == "" {
		mediaURL = ct.videoURL
	}
	m := &igMedia{
		IGMedia: IGMedia{
			ID:               id,
			ContainerID:      ct.id,
			MediaType:        mediaType,
			MediaProductType: productType,
			Caption:          ct.caption,
			Permalink:        permalink,
			MediaURL:         mediaURL,
			ThumbnailURL:     ct.coverURL,
			Children:         append([]string(nil), ct.children...),
			PublishedAt:      x.now,
		},
		acct:        a.IGUserID,
		fromPublish: true,
	}
	x.c.addIGMedia(m)
	ct.mediaID = id

	body := x.tmpl("ig/media_publish_ok")
	set(body, "id", id)
	return x.ok(body)
}

// handleIGPublishingLimit serves GET /{v}/{ig-user-id}/content_publishing_limit?fields=config,quota_usage.
func handleIGPublishingLimit(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	win := time.Duration(a.QuotaDuration) * time.Second
	if win <= 0 {
		win = quotaWindow
	}
	usage := 0
	for _, id := range x.c.igMediaOrder {
		m := x.c.igMedia[id]
		if m == nil || m.acct != a.IGUserID || !m.fromPublish {
			continue
		}
		if x.now.Sub(m.PublishedAt) < win && !m.PublishedAt.After(x.now) {
			usage++
		}
	}
	body := x.tmpl("ig/content_publishing_limit")
	data, _ := body["data"].([]any)
	for _, it := range data {
		row, _ := it.(map[string]any)
		set(row, "quota_usage", usage)
		if cfg := obj(row, "config"); cfg != nil {
			set(cfg, "quota_total", a.QuotaTotal)
			set(cfg, "quota_duration", a.QuotaDuration)
		}
	}
	return x.ok(body)
}

// handleIGMediaGet serves GET /{v}/{ig-media-id}?fields=id,permalink,media_type,timestamp,caption,...
func handleIGMediaGet(x *exchange) response {
	m := x.c.igMedia[x.parts[0]]
	if m == nil || m.deleted {
		return x.failGraph(http.StatusNotFound, 100, 33, "Unsupported get request. Object with ID does not exist.")
	}
	fields := x.params.Get("fields")
	if strings.EqualFold(m.MediaProductType, "STORY") && (strings.Contains(fields, "like_count") || strings.Contains(fields, "comments_count")) {
		return x.failGraph(http.StatusBadRequest, 100, 0, "Tried accessing nonexisting field (like_count) on node type (IGMedia)")
	}
	body := x.tmpl("ig/media_get_permalink")
	set(body, "id", m.ID)
	set(body, "media_type", m.MediaType)
	set(body, "media_product_type", m.MediaProductType)
	set(body, "permalink", m.Permalink)
	set(body, "timestamp", m.PublishedAt.Format(timestampLayout))
	if m.Caption == "" {
		delete(body, "caption")
	} else {
		set(body, "caption", m.Caption)
	}
	if strings.Contains(fields, "media_url") && m.MediaURL != "" {
		body["media_url"] = m.MediaURL
	}
	if strings.Contains(fields, "thumbnail_url") && m.ThumbnailURL != "" {
		body["thumbnail_url"] = m.ThumbnailURL
	}
	if strings.Contains(fields, "like_count") && !strings.EqualFold(m.MediaProductType, "STORY") {
		body["like_count"] = 120
	}
	if strings.Contains(fields, "comments_count") && !strings.EqualFold(m.MediaProductType, "STORY") {
		body["comments_count"] = 14
	}
	if strings.Contains(fields, "children") && len(m.Children) > 0 {
		ch := make([]any, 0, len(m.Children))
		for _, cid := range m.Children {
			ch = append(ch, map[string]any{"id": cid, "media_type": "IMAGE"})
		}
		body["children"] = map[string]any{"data": ch}
	}
	return x.ok(body)
}

func routeIGFieldExpansion(fields string) string {
	switch {
	case strings.Contains(fields, "business_discovery"):
		return "ig_business_discovery"
	case strings.Contains(fields, "mentioned_media"):
		return "ig_mentioned_media"
	case strings.Contains(fields, "mentioned_comment"):
		return "ig_mentioned_comment"
	default:
		return ""
	}
}

func extractFieldArg(fields, prefix string) string {
	idx := strings.Index(fields, prefix)
	if idx < 0 {
		return ""
	}
	rest := fields[idx+len(prefix):]
	end := strings.IndexByte(rest, ')')
	if end <= 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

// handleIGMediaDelete serves DELETE /{v}/{ig-media-id}.
func handleIGMediaDelete(x *exchange) response {
	if !x.igHasAnyScope("instagram_content_publish", "instagram_business_content_publish") {
		return x.fail("missing_permission")
	}
	m := x.c.igMedia[x.parts[0]]
	if m == nil || m.deleted || m.acct != x.igAcct.IGUserID {
		return x.failGraph(http.StatusNotFound, 100, 33, "Unsupported delete request. Object with ID does not exist.")
	}
	m.deleted = true
	return x.ok(x.tmpl("ig/media_delete_ok"))
}

// handleIGMediaToggleComments serves POST /{v}/{ig-media-id}?comment_enabled=true|false.
func handleIGMediaToggleComments(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	m := x.c.igMedia[x.parts[0]]
	if m == nil || m.deleted || m.acct != x.igAcct.IGUserID {
		return x.failGraph(http.StatusNotFound, 100, 33, "Unsupported post request. Object with ID does not exist.")
	}
	switch strings.ToLower(strings.TrimSpace(x.params.Get("comment_enabled"))) {
	case "true":
		v := true
		m.commentsEnabled = &v
		return x.ok(x.tmpl("ig/media_delete_ok"))
	case "false":
		v := false
		m.commentsEnabled = &v
		return x.ok(x.tmpl("ig/media_delete_ok"))
	default:
		return x.fail("error_invalid_param")
	}
}

// handleIGBusinessDiscovery serves GET /{v}/{ig}?fields=business_discovery.username({u}){...}.
func handleIGBusinessDiscovery(x *exchange) response {
	if x.igAcct.Profile == IGProfileIGLogin {
		return x.failGraph(http.StatusBadRequest, 100, 0, "business_discovery is not supported on Instagram Login")
	}
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	fields := x.params.Get("fields")
	username := extractFieldArg(fields, "business_discovery.username(")
	if username == "" {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("ig/business_discovery_ok")
	set(body, "id", x.igAcct.IGUserID)
	if bd := obj(body, "business_discovery"); bd != nil {
		set(bd, "username", username)
		if strings.Contains(fields, ".after(") {
			if med := obj(bd, "media"); med != nil {
				med["data"] = []any{}
				delete(med, "paging")
			}
		}
	}
	return x.ok(body)
}

// handleIGHashtagSearch serves GET /{v}/ig_hashtag_search?user_id={ig}&q={tag}.
func handleIGHashtagSearch(x *exchange) response {
	if x.igAcct.Profile == IGProfileIGLogin {
		return x.failGraph(http.StatusBadRequest, 100, 0, "ig_hashtag_search is not supported on Instagram Login")
	}
	if strings.TrimSpace(x.params.Get("q")) == "" {
		return x.fail("error_invalid_param")
	}
	if uid := strings.TrimSpace(x.params.Get("user_id")); uid != "" && uid != "me" && uid != x.igAcct.IGUserID {
		return x.fail("error_invalid_param")
	}
	return x.ok(x.tmpl("ig/hashtag_search"))
}

// handleIGHashtagMedia serves GET /{v}/{hashtag_id}/{top_media|recent_media}.
func handleIGHashtagMedia(x *exchange) response {
	if x.igAcct.Profile == IGProfileIGLogin {
		return x.failGraph(http.StatusBadRequest, 100, 0, "hashtag media is not supported on Instagram Login")
	}
	body := x.tmpl("ig/hashtag_media")
	if strings.TrimSpace(x.params.Get("after")) != "" {
		body["data"] = []any{}
		delete(body, "paging")
	}
	return x.ok(body)
}

// handleIGMentionsTags serves GET /{v}/{ig}/tags.
func handleIGMentionsTags(x *exchange) response {
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("ig/mentions_tags")
	if strings.TrimSpace(x.params.Get("after")) != "" {
		body["data"] = []any{}
		delete(body, "paging")
	}
	return x.ok(body)
}

// handleIGMentionedMedia serves GET /{v}/{ig}?fields=mentioned_media.media_id({id}){...}.
func handleIGMentionedMedia(x *exchange) response {
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	mid := extractFieldArg(x.params.Get("fields"), "mentioned_media.media_id(")
	if mid == "" {
		return x.fail("error_invalid_param")
	}
	mm := map[string]any{
		"id":                 mid,
		"caption":            "Mentioning @" + x.igAcct.Username + " in a photo",
		"media_type":         "IMAGE",
		"media_product_type": "FEED",
		"permalink":          "https://www.instagram.com/p/MM" + mid + "/",
		"timestamp":          x.now.Format(timestampLayout),
		"media_url":          "https://scontent.cdninstagram.com/v/mm_" + mid + ".jpg",
		"username":           "mention_author",
		"like_count":         42,
		"comments_count":     5,
	}
	if m := x.c.igMedia[mid]; m != nil && !m.deleted {
		mm["caption"] = m.Caption
		mm["media_type"] = m.MediaType
		mm["media_product_type"] = m.MediaProductType
		mm["permalink"] = m.Permalink
		mm["timestamp"] = m.PublishedAt.Format(timestampLayout)
		if m.MediaURL != "" {
			mm["media_url"] = m.MediaURL
		}
	}
	return x.ok(map[string]any{
		"id":              x.igAcct.IGUserID,
		"mentioned_media": mm,
	})
}

// handleIGMentionedComment serves GET /{v}/{ig}?fields=mentioned_comment.comment_id({id}){...}.
func handleIGMentionedComment(x *exchange) response {
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	cid := extractFieldArg(x.params.Get("fields"), "mentioned_comment.comment_id(")
	if cid == "" {
		return x.fail("error_invalid_param")
	}
	mc := map[string]any{
		"id":         cid,
		"text":       "Hey @" + x.igAcct.Username + " check this out!",
		"timestamp":  x.now.Format(timestampLayout),
		"username":   "mention_commenter",
		"like_count": 3,
		"media": map[string]any{
			"id":         "17900000000050001",
			"media_type": "IMAGE",
			"permalink":  "https://www.instagram.com/p/TAG00001/",
			"caption":    "Original tagged post",
			"timestamp":  x.now.Format(timestampLayout),
		},
	}
	if cm := x.c.igComments[cid]; cm != nil && x.c.igCommentVisible(cm) {
		mc["text"] = cm.text
		mc["username"] = cm.username
		mc["timestamp"] = cm.timestamp.Format(timestampLayout)
		mc["like_count"] = cm.likeCount
	}
	return x.ok(map[string]any{
		"id":                x.igAcct.IGUserID,
		"mentioned_comment": mc,
	})
}

// handleIGCollabInvitesList serves GET /{v}/{ig}/collaboration_invites.
func handleIGCollabInvitesList(x *exchange) response {
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("ig/collab_invites_ok")
	if strings.TrimSpace(x.params.Get("after")) != "" {
		body["data"] = []any{}
		delete(body, "paging")
	}
	return x.ok(body)
}

// handleIGCollabInvitesRespond serves POST /{v}/{ig}/collaboration_invites.
func handleIGCollabInvitesRespond(x *exchange) response {
	if _, ok := x.igUser(); !ok {
		return x.fail("error_invalid_param")
	}
	if !x.igHasAnyScope("instagram_content_publish", "instagram_business_content_publish") {
		return x.fail("missing_permission")
	}
	mediaID := ""
	if x.jsonBody != nil {
		mediaID, _ = x.jsonBody["media_id"].(string)
	}
	if strings.TrimSpace(mediaID) == "" {
		mediaID = x.params.Get("media_id")
	}
	if strings.TrimSpace(mediaID) == "" {
		return x.fail("error_invalid_param")
	}
	return x.ok(x.tmpl("ig/media_delete_ok"))
}

func (x *exchange) igHasCommentScope() bool {
	return x.igHasAnyScope("instagram_manage_comments", "instagram_business_manage_comments")
}

func (x *exchange) igHasInsightsScope() bool {
	return x.igHasAnyScope("instagram_manage_insights", "instagram_business_manage_insights")
}

func (x *exchange) liveIGComment(id string) *igComment {
	cm := x.c.igComments[id]
	if !x.c.igCommentVisible(cm) || !x.c.igCommentOwnedBy(cm, x.igAcct.IGUserID) {
		return nil
	}
	return cm
}

func paginateIGComments(items []*igComment, after string, rawLimit string) ([]*igComment, int, bool) {
	if after != "" {
		if idx := slices.IndexFunc(items, func(cm *igComment) bool { return cm.id == after }); idx >= 0 {
			items = items[idx+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
		limit = min(n, maxListLimit)
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	return items, limit, hasMore
}

func renderIGCommentFields(tmpl map[string]any, cm *igComment) map[string]any {
	row := cloneMap(tmpl)
	set(row, "id", cm.id)
	set(row, "text", cm.text)
	set(row, "timestamp", cm.timestamp.Format(timestampLayout))
	set(row, "username", cm.username)
	set(row, "like_count", cm.likeCount)
	set(row, "hidden", cm.hidden)
	return row
}

func setIGCommentsPaging(body map[string]any, items []*igComment, hasMore bool, host, apiVer, path string, limit int) {
	paging := obj(body, "paging")
	if paging == nil {
		return
	}
	if len(items) == 0 {
		delete(body, "paging")
		return
	}
	if cur := obj(paging, "cursors"); cur != nil {
		set(cur, "before", items[0].id)
		set(cur, "after", items[len(items)-1].id)
	}
	if hasMore {
		nextURL := fmt.Sprintf("https://%s/%s/%s?limit=%d&after=%s", host, apiVer, path, limit, items[len(items)-1].id)
		set(paging, "next", nextURL)
	} else {
		delete(paging, "next")
	}
}

func (c *core) igHostFor(a *igAccount) string {
	if a != nil && a.Profile == IGProfileIGLogin {
		return igHostInstagram
	}
	return igHostFacebook
}

// handleIGCommentsList serves GET /{v}/{ig-media-id}/comments?fields=...&limit=&after=.
func handleIGCommentsList(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	m := x.c.igMedia[x.parts[0]]
	if m == nil || m.acct != x.igAcct.IGUserID {
		return x.fail("ig/error_comment_not_found")
	}

	var top []*igComment
	repliesByParent := map[string][]*igComment{}
	for _, id := range x.c.igCommentOrder {
		cm := x.c.igComments[id]
		if cm == nil || cm.mediaID != m.ID || !x.c.igCommentVisible(cm) {
			continue
		}
		if cm.parentID == "" {
			top = append(top, cm)
		} else {
			repliesByParent[cm.parentID] = append(repliesByParent[cm.parentID], cm)
		}
	}

	items, limit, hasMore := paginateIGComments(top, x.params.Get("after"), x.params.Get("limit"))

	tmplName := "ig/comments_list_page2"
	if hasMore {
		tmplName = "ig/comments_list_page1"
	}
	body := x.tmpl(tmplName)
	page1Tmpl := x.tmpl("ig/comments_list_page1")
	itemTmpl := firstItem(page1Tmpl)
	var replyTmpl map[string]any
	if repObj := obj(itemTmpl, "replies"); repObj != nil {
		replyTmpl = firstItem(repObj)
	}

	fields := x.params.Get("fields")
	includeReplies := fields == "" || strings.Contains(fields, "replies")

	data := make([]any, 0, len(items))
	for _, cm := range items {
		row := renderIGCommentFields(itemTmpl, cm)
		reps := repliesByParent[cm.id]
		if includeReplies && len(reps) > 0 && replyTmpl != nil {
			repRows := make([]any, 0, len(reps))
			for _, r := range reps {
				repRows = append(repRows, renderIGCommentFields(replyTmpl, r))
			}
			row["replies"] = map[string]any{"data": repRows}
		} else {
			delete(row, "replies")
		}
		data = append(data, row)
	}
	body["data"] = data
	setIGCommentsPaging(body, items, hasMore, x.c.igHostFor(x.igAcct), x.igAcct.APIVersion, m.ID+"/comments", limit)
	return x.ok(body)
}

// handleIGCommentGet serves GET /{v}/{ig-comment-id}.
func handleIGCommentGet(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	cm := x.liveIGComment(x.parts[0])
	if cm == nil {
		return x.fail("ig/error_comment_not_found")
	}
	itemTmpl := firstItem(x.tmpl("ig/comments_list_page2"))
	return x.ok(renderIGCommentFields(itemTmpl, cm))
}

// handleIGCommentRepliesList serves GET /{v}/{ig-comment-id}/replies.
func handleIGCommentRepliesList(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	parent := x.liveIGComment(x.parts[0])
	if parent == nil {
		return x.fail("ig/error_comment_not_found")
	}
	var reps []*igComment
	for _, id := range x.c.igCommentOrder {
		cm := x.c.igComments[id]
		if cm != nil && cm.parentID == parent.id && x.c.igCommentVisible(cm) {
			reps = append(reps, cm)
		}
	}
	items, limit, hasMore := paginateIGComments(reps, x.params.Get("after"), x.params.Get("limit"))
	body := x.tmpl("ig/comment_replies_list")
	itemTmpl := firstItem(body)
	data := make([]any, 0, len(items))
	for _, cm := range items {
		data = append(data, renderIGCommentFields(itemTmpl, cm))
	}
	body["data"] = data
	setIGCommentsPaging(body, items, hasMore, x.c.igHostFor(x.igAcct), x.igAcct.APIVersion, parent.id+"/replies", limit)
	return x.ok(body)
}

// handleIGCommentCreate serves POST /{v}/{ig-media-id}/comments?message=... (or form/JSON body).
func handleIGCommentCreate(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	m := x.c.igMedia[x.parts[0]]
	if m == nil || m.deleted || m.acct != x.igAcct.IGUserID {
		return x.fail("ig/error_comment_not_found")
	}
	msg := x.params.Get("message")
	if strings.TrimSpace(msg) == "" {
		return x.fail("error_invalid_param")
	}
	x.c.nIGComment++
	id := fmt.Sprintf("17858893269%06d", x.c.nIGComment)
	x.c.addIGComment(&igComment{
		id:        id,
		mediaID:   m.ID,
		parentID:  "",
		text:      msg,
		username:  x.igAcct.Username,
		hidden:    false,
		timestamp: x.now,
		likeCount: 0,
	})
	body := x.tmpl("ig/comment_reply_create")
	set(body, "id", id)
	return x.ok(body)
}

// handleIGRupload serves POST /ig-api-upload/{v}/{container_id} for resumable video uploads.
func handleIGRupload(x *exchange) response {
	cid := x.parts[len(x.parts)-1]
	ct := x.c.igContainers[cid]
	if ct == nil || ct.acct != x.igAcct.IGUserID {
		return x.fail("error_invalid_param")
	}
	return x.ok(map[string]any{"success": true})
}

// handleIGCommentRepliesCreate serves POST /{v}/{ig-comment-id}/replies?message=... (or form/JSON body).
func handleIGCommentRepliesCreate(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	parent := x.liveIGComment(x.parts[0])
	if parent == nil {
		return x.fail("ig/error_comment_not_found")
	}
	if parent.parentID != "" {
		return x.fail("error_invalid_param")
	}
	msg := x.params.Get("message")
	if strings.TrimSpace(msg) == "" {
		return x.fail("error_invalid_param")
	}
	x.c.nIGComment++
	id := fmt.Sprintf("17858893269%06d", x.c.nIGComment)
	x.c.addIGComment(&igComment{
		id:        id,
		mediaID:   parent.mediaID,
		parentID:  parent.id,
		text:      msg,
		username:  x.igAcct.Username,
		hidden:    false,
		timestamp: x.now,
		likeCount: 0,
	})
	body := x.tmpl("ig/comment_reply_create")
	set(body, "id", id)
	return x.ok(body)
}

// handleIGCommentHide serves POST /{v}/{ig-comment-id}?hide=true|false.
func handleIGCommentHide(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	cm := x.liveIGComment(x.parts[0])
	if cm == nil {
		return x.fail("ig/error_comment_not_found")
	}
	switch strings.ToLower(strings.TrimSpace(x.params.Get("hide"))) {
	case "true":
		cm.hidden = true
		return x.ok(x.tmpl("ig/comment_hide"))
	case "false":
		cm.hidden = false
		return x.ok(x.tmpl("ig/comment_unhide"))
	default:
		return x.fail("error_invalid_param")
	}
}

// handleIGCommentDelete serves DELETE /{v}/{ig-comment-id}.
func handleIGCommentDelete(x *exchange) response {
	if !x.igHasCommentScope() {
		return x.fail("ig/error_comments_permission")
	}
	cm := x.liveIGComment(x.parts[0])
	if cm == nil {
		return x.fail("ig/error_comment_not_found")
	}
	cm.deleted = true
	return x.ok(x.tmpl("ig/comment_delete"))
}

type igInsightMeta struct {
	title       string
	description string
	baseValue   int
}

var igMediaMetrics = map[string]igInsightMeta{
	"reach":              {title: "Accounts Reached", description: "The number of unique accounts that have seen this media.", baseValue: 1200},
	"likes":              {title: "Likes", description: "The number of likes on this media.", baseValue: 150},
	"comments":           {title: "Comments", description: "The number of comments on this media.", baseValue: 25},
	"shares":             {title: "Shares", description: "The number of shares of this media.", baseValue: 18},
	"saved":              {title: "Saved", description: "The number of saves of this media.", baseValue: 42},
	"views":              {title: "Views", description: "The number of times this media was viewed.", baseValue: 1850},
	"total_interactions": {title: "Total Interactions", description: "The total number of interactions with this media.", baseValue: 235},
}

var igStoryMetrics = map[string]igInsightMeta{
	"views":              {title: "Views", description: "The number of times this story was viewed.", baseValue: 940},
	"reach":              {title: "Reach", description: "The number of unique accounts that viewed this story.", baseValue: 810},
	"replies":            {title: "Replies", description: "The number of replies to this story.", baseValue: 14},
	"shares":             {title: "Shares", description: "The number of shares of this story.", baseValue: 22},
	"taps_forward":       {title: "Taps Forward", description: "The number of taps to see the next story.", baseValue: 410},
	"taps_back":          {title: "Taps Back", description: "The number of taps to see the previous story.", baseValue: 65},
	"exits":              {title: "Exits", description: "The number of times someone exited the story.", baseValue: 88},
	"navigation":         {title: "Navigation", description: "Total story navigation actions.", baseValue: 563},
	"follows":            {title: "Follows", description: "Accounts that followed from this story.", baseValue: 9},
	"profile_visits":     {title: "Profile Visits", description: "Profile visits generated by this story.", baseValue: 37},
	"profile_activity":   {title: "Profile Activity", description: "Actions taken on the profile from this story.", baseValue: 46},
	"total_interactions": {title: "Total Interactions", description: "Total interactions with this story.", baseValue: 36},
}

var igUserMetrics = map[string]igInsightMeta{
	"reach":              {title: "Reach", description: "The number of unique accounts that have seen any of your content.", baseValue: 310},
	"views":              {title: "Views", description: "The number of times your content was viewed.", baseValue: 520},
	"accounts_engaged":   {title: "Accounts Engaged", description: "The number of unique accounts that interacted with your content.", baseValue: 85},
	"total_interactions": {title: "Total Interactions", description: "The total number of interactions across your content.", baseValue: 140},
	"follower_count":     {title: "Follower Count", description: "The number of followers gained on each day.", baseValue: 1250},
	"profile_views":      {title: "Profile Views", description: "The number of times your profile was viewed.", baseValue: 64},
}

func parseMetricNames(raw, fallback string) []string {
	if strings.TrimSpace(raw) == "" {
		raw = fallback
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func parseIGInsightsDate(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), true
	}
	return parseTimeParam(s)
}

func utcMidnight(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// handleIGInsights serves GET /{v}/{ig-media-id}/insights and GET /{v}/{ig-user-id}/insights.
func handleIGInsights(x *exchange) response {
	if !x.igHasInsightsScope() {
		return x.fail("ig/error_comments_permission")
	}
	target := x.parts[0]
	if target == "me" || x.c.igAccounts[target] != nil {
		return handleIGUserInsights(x)
	}
	if m := x.c.igMedia[target]; m != nil {
		return handleIGMediaInsights(x, m)
	}
	return x.fail("ig/error_comment_not_found")
}

func handleIGMediaInsights(x *exchange, m *igMedia) response {
	if m.acct != x.igAcct.IGUserID {
		return x.fail("error_invalid_param")
	}
	metricsTable := igMediaMetrics
	defaultMetrics := "reach,likes,comments,shares,saved,views,total_interactions"
	if strings.EqualFold(m.MediaProductType, "STORIES") {
		metricsTable = igStoryMetrics
		defaultMetrics = "views,reach,replies,shares,navigation"
	}
	names := parseMetricNames(x.params.Get("metric"), defaultMetrics)
	for _, n := range names {
		if _, ok := metricsTable[n]; !ok {
			return x.fail("ig/error_insights_metric")
		}
	}
	body := x.tmpl("ig/media_insights")
	itemTmpl := firstItem(body)
	data := make([]any, 0, len(names))
	for _, n := range names {
		meta := metricsTable[n]
		val := meta.baseValue
		if n == "comments" {
			liveCount := 0
			for _, id := range x.c.igCommentOrder {
				cm := x.c.igComments[id]
				if cm != nil && cm.mediaID == m.ID && cm.parentID == "" && x.c.igCommentVisible(cm) {
					liveCount++
				}
			}
			if liveCount > 0 {
				val = liveCount
			}
		}
		row := cloneMap(itemTmpl)
		set(row, "name", n)
		set(row, "period", "lifetime")
		set(row, "title", meta.title)
		set(row, "description", meta.description)
		set(row, "id", m.ID+"/insights/"+n+"/lifetime")
		row["values"] = []any{map[string]any{"value": val}}
		data = append(data, row)
	}
	body["data"] = data
	return x.ok(body)
}

func handleIGUserInsights(x *exchange) response {
	a, ok := x.igUser()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if period := strings.TrimSpace(x.params.Get("period")); period != "" && period != "day" {
		return x.fail("error_invalid_param")
	}
	names := parseMetricNames(x.params.Get("metric"), "reach,views,accounts_engaged,total_interactions,follower_count")
	for _, n := range names {
		if _, ok := igUserMetrics[n]; !ok {
			return x.fail("ig/error_insights_metric")
		}
	}

	sinceStr := x.params.Get("since")
	untilStr := x.params.Get("until")
	since, hasSince := parseIGInsightsDate(sinceStr)
	until, hasUntil := parseIGInsightsDate(untilStr)
	if (sinceStr != "" && !hasSince) || (untilStr != "" && !hasUntil) {
		return x.fail("error_invalid_param")
	}
	var startDay, endDay time.Time
	switch {
	case hasSince && hasUntil:
		startDay, endDay = utcMidnight(since), utcMidnight(until)
	case hasSince:
		startDay, endDay = utcMidnight(since), utcMidnight(x.now)
	case hasUntil:
		endDay = utcMidnight(until)
		startDay = endDay.AddDate(0, 0, -6)
	default:
		endDay = utcMidnight(x.now)
		startDay = endDay.AddDate(0, 0, -6)
	}
	if startDay.After(endDay) {
		return x.fail("error_invalid_param")
	}

	body := x.tmpl("ig/user_insights_day")
	itemTmpl := firstItem(body)
	data := make([]any, 0, len(names))
	for _, n := range names {
		meta := igUserMetrics[n]
		var values []any
		dayIdx := 0
		for d := startDay; !d.After(endDay); d = d.AddDate(0, 0, 1) {
			values = append(values, map[string]any{
				"value":    meta.baseValue + dayIdx*15,
				"end_time": d.Format(timestampLayout),
			})
			dayIdx++
		}
		row := cloneMap(itemTmpl)
		set(row, "name", n)
		set(row, "period", "day")
		set(row, "title", meta.title)
		set(row, "description", meta.description)
		set(row, "id", a.IGUserID+"/insights/"+n+"/day")
		row["values"] = values
		data = append(data, row)
	}
	body["data"] = data
	return x.ok(body)
}

const (
	igDMMaxSendsPerSecond = 2
	igDMRateWindow        = time.Second
	igDMStandardWindow    = 24 * time.Hour
	igDMHumanAgentWindow  = 7 * 24 * time.Hour
)

func (x *exchange) igUserOrPage() (*igAccount, bool) {
	if x.igAcct == nil {
		return nil, false
	}
	seg := x.parts[0]
	if seg == "me" || seg == x.igAcct.IGUserID || (x.igAcct.PageID != "" && seg == x.igAcct.PageID) {
		return x.igAcct, true
	}
	return nil, false
}

func (x *exchange) igHasMessagingScope() bool {
	return x.igHasAnyScope("instagram_manage_messages", "instagram_business_manage_messages")
}

// handleIGDMConversations serves GET /{v}/{ig-user-id}/conversations?platform=instagram&fields=...&limit=&after=.
func handleIGDMConversations(x *exchange) response {
	a, ok := x.igUserOrPage()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if a.MessagesAccessDisabled {
		return x.fail("ig/messaging/error_dm_access_disabled")
	}
	if !x.igHasMessagingScope() {
		return x.fail("missing_permission")
	}
	if platform := strings.TrimSpace(x.params.Get("platform")); platform != "" && platform != "instagram" {
		return x.fail("error_invalid_param")
	}

	var convs []*igConversation
	for _, id := range x.c.igConversationOrder {
		if conv := x.c.igConversations[id]; conv != nil && conv.acct == a.IGUserID {
			convs = append(convs, conv)
		}
	}
	sort.SliceStable(convs, func(i, j int) bool {
		return convs[i].updatedAt.After(convs[j].updatedAt)
	})

	if after := x.params.Get("after"); after != "" {
		if idx := slices.IndexFunc(convs, func(c *igConversation) bool { return c.id == after }); idx >= 0 {
			convs = convs[idx+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(x.params.Get("limit")); err == nil && n > 0 {
		limit = min(n, maxListLimit)
	}
	hasMore := len(convs) > limit
	if hasMore {
		convs = convs[:limit]
	}

	body := x.tmpl("ig/messaging/conversations_page1")
	itemTmpl := firstItem(body)
	data := make([]any, 0, len(convs))
	for _, conv := range convs {
		row := cloneMap(itemTmpl)
		set(row, "id", conv.id)
		set(row, "updated_time", conv.updatedAt.Format(timestampLayout))
		set(row, "participants", map[string]any{
			"data": []any{
				map[string]any{"id": a.IGUserID, "username": a.Username},
				map[string]any{"id": conv.participantID, "username": conv.participantUsername},
			},
		})
		data = append(data, row)
	}
	body["data"] = data

	if paging := obj(body, "paging"); paging != nil {
		if len(convs) == 0 {
			delete(body, "paging")
		} else {
			if cur := obj(paging, "cursors"); cur != nil {
				set(cur, "before", convs[0].id)
				set(cur, "after", convs[len(convs)-1].id)
			}
			if hasMore {
				nextURL := fmt.Sprintf("https://%s/%s/%s/conversations?platform=instagram&limit=%d&after=%s",
					x.c.igHostFor(a), a.APIVersion, a.IGUserID, limit, convs[len(convs)-1].id)
				set(paging, "next", nextURL)
			} else {
				delete(paging, "next")
			}
		}
	}
	return x.ok(body)
}

// handleIGDMThread serves GET /{v}/{conversation-id}?fields=messages{...}&limit=&after=.
func handleIGDMThread(x *exchange) response {
	if x.igAcct.MessagesAccessDisabled {
		return x.fail("ig/messaging/error_dm_access_disabled")
	}
	if !x.igHasMessagingScope() {
		return x.fail("missing_permission")
	}
	conv := x.c.igConversations[x.parts[0]]
	if conv == nil || conv.acct != x.igAcct.IGUserID {
		return x.fail("error_invalid_param")
	}

	var msgs []*igMessage
	for i := len(x.c.igMessageOrder) - 1; i >= 0; i-- {
		m := x.c.igMessages[x.c.igMessageOrder[i]]
		if m != nil && m.acct == x.igAcct.IGUserID && m.ConversationID == conv.id {
			msgs = append(msgs, m)
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool {
		return msgs[i].At.After(msgs[j].At)
	})

	if after := x.params.Get("after"); after != "" {
		if idx := slices.IndexFunc(msgs, func(m *igMessage) bool { return m.ID == after }); idx >= 0 {
			msgs = msgs[idx+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(x.params.Get("limit")); err == nil && n > 0 {
		limit = min(n, maxListLimit)
	}
	hasMore := len(msgs) > limit
	if hasMore {
		msgs = msgs[:limit]
	}

	body := x.tmpl("ig/messaging/conversation_messages")
	set(body, "id", conv.id)
	messagesObj := obj(body, "messages")
	msgTmpl := firstItem(messagesObj)
	data := make([]any, 0, len(msgs))
	for _, m := range msgs {
		row := cloneMap(msgTmpl)
		set(row, "id", m.ID)
		set(row, "created_time", m.At.Format(timestampLayout))
		set(row, "message", m.Text)
		fromUser := conv.participantUsername
		if m.From == x.igAcct.IGUserID {
			fromUser = x.igAcct.Username
		}
		toUser := x.igAcct.Username
		if m.To == conv.participantID {
			toUser = conv.participantUsername
		}
		set(row, "from", map[string]any{"id": m.From, "username": fromUser})
		set(row, "to", map[string]any{"data": []any{map[string]any{"id": m.To, "username": toUser}}})
		data = append(data, row)
	}
	messagesObj["data"] = data

	if paging := obj(messagesObj, "paging"); paging != nil {
		if len(msgs) == 0 {
			delete(messagesObj, "paging")
		} else {
			if cur := obj(paging, "cursors"); cur != nil {
				set(cur, "before", msgs[0].ID)
				set(cur, "after", msgs[len(msgs)-1].ID)
			}
			if hasMore {
				nextURL := fmt.Sprintf("https://%s/%s/%s?fields=messages&limit=%d&after=%s",
					x.c.igHostFor(x.igAcct), x.igAcct.APIVersion, conv.id, limit, msgs[len(msgs)-1].ID)
				set(paging, "next", nextURL)
			} else {
				delete(paging, "next")
			}
		}
	}
	return x.ok(body)
}

func extractIGDMSendParams(x *exchange) (recipientID, commentID, text, tag, senderAction string, hasRichBody bool) {
	if x.jsonBody != nil {
		if rec := obj(x.jsonBody, "recipient"); rec != nil {
			recipientID, _ = rec["id"].(string)
			commentID, _ = rec["comment_id"].(string)
		}
		if msg := obj(x.jsonBody, "message"); msg != nil {
			text, _ = msg["text"].(string)
			if att := obj(msg, "attachment"); att != nil {
				hasRichBody = true
			}
		}
		if sa, _ := x.jsonBody["sender_action"].(string); strings.TrimSpace(sa) != "" {
			senderAction = strings.TrimSpace(sa)
			hasRichBody = true
		}
		tag, _ = x.jsonBody["tag"].(string)
	}
	if recipientID == "" && commentID == "" {
		if raw := x.params.Get("recipient"); raw != "" {
			if rec, err := decodeObject([]byte(raw)); err == nil {
				recipientID, _ = rec["id"].(string)
				commentID, _ = rec["comment_id"].(string)
			}
		}
	}
	if text == "" {
		if raw := x.params.Get("message"); raw != "" {
			if msg, err := decodeObject([]byte(raw)); err == nil {
				text, _ = msg["text"].(string)
				if att := obj(msg, "attachment"); att != nil {
					hasRichBody = true
				}
			}
		}
	}
	if tag == "" {
		tag = x.params.Get("tag")
	}
	return strings.TrimSpace(recipientID), strings.TrimSpace(commentID), text, strings.TrimSpace(tag), senderAction, hasRichBody
}

// handleIGDMSend serves POST /{v}/{ig-user-id}/messages (standard DM, rich DM, and comment private replies).
func handleIGDMSend(x *exchange) response {
	a, ok := x.igUserOrPage()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if a.MessagesAccessDisabled {
		return x.fail("ig/messaging/error_dm_access_disabled")
	}
	if !x.igHasMessagingScope() {
		return x.fail("missing_permission")
	}

	recipientID, commentID, text, tag, senderAction, hasRichBody := extractIGDMSendParams(x)
	if (recipientID == "" && commentID == "") || (strings.TrimSpace(text) == "" && !hasRichBody) {
		return x.fail("error_invalid_param")
	}
	if tag != "" && tag != "HUMAN_AGENT" {
		return x.fail("error_invalid_param")
	}

	// Per-account sliding 1-second rate limit (max 2 sends/s).
	recent := x.c.igSendTimes[a.IGUserID][:0]
	for _, ts := range x.c.igSendTimes[a.IGUserID] {
		if !x.now.Before(ts) && x.now.Sub(ts) < igDMRateWindow {
			recent = append(recent, ts)
		}
	}
	x.c.igSendTimes[a.IGUserID] = recent
	if len(recent) >= igDMMaxSendsPerSecond {
		return x.fail("ig/messaging/error_dm_rate_limited")
	}

	// Private reply to comment: POST /{dmBase}/messages with recipient.comment_id (STORY-23-01).
	if commentID != "" {
		if len(text) > 1000 {
			return x.fail("error_invalid_param")
		}
		cm := x.liveIGComment(commentID)
		if cm == nil {
			return x.fail("ig/error_comment_not_found")
		}
		if x.now.Sub(cm.timestamp) > igDMHumanAgentWindow {
			return x.fail("ig/messaging/error_dm_outside_window")
		}
		x.c.igSendTimes[a.IGUserID] = append(x.c.igSendTimes[a.IGUserID], x.now)
		x.c.nIGMessage++
		mid := fmt.Sprintf("mid_priv_reply_%04d", x.c.nIGMessage)
		body := x.tmpl("ig/messaging/private_reply_ok")
		set(body, "message_id", mid)
		return x.ok(body)
	}

	conv := x.c.findIGConversation(a.IGUserID, recipientID)
	var lastUserMsg time.Time
	if conv != nil {
		for _, id := range x.c.igMessageOrder {
			m := x.c.igMessages[id]
			if m != nil && m.acct == a.IGUserID && m.ConversationID == conv.id && !m.Echo && m.From == recipientID {
				if m.At.After(lastUserMsg) {
					lastUserMsg = m.At
				}
			}
		}
	}
	if lastUserMsg.IsZero() {
		return x.fail("ig/messaging/error_dm_no_user_message")
	}

	window := igDMStandardWindow
	if tag == "HUMAN_AGENT" {
		window = igDMHumanAgentWindow
	}
	if x.now.Before(lastUserMsg) || x.now.Sub(lastUserMsg) >= window {
		return x.fail("ig/messaging/error_dm_outside_window")
	}

	x.c.igSendTimes[a.IGUserID] = append(x.c.igSendTimes[a.IGUserID], x.now)
	x.c.nIGMessage++
	mid := fmt.Sprintf("mid_sent_%04d", x.c.nIGMessage)
	storedText := text
	if storedText == "" && senderAction != "" {
		storedText = "[" + senderAction + "]"
	} else if storedText == "" && hasRichBody {
		storedText = "[attachment]"
	}
	x.c.addIGMessage(&igMessage{
		IGMessage: IGMessage{
			ID:             mid,
			ConversationID: conv.id,
			From:           a.IGUserID,
			To:             recipientID,
			Text:           storedText,
			At:             x.now,
			Echo:           true,
			Tag:            tag,
		},
		acct: a.IGUserID,
	})

	body := x.tmpl("ig/messaging/send_ok")
	set(body, "recipient_id", recipientID)
	set(body, "message_id", mid)
	return x.ok(body)
}

// handleIGMessengerProfile serves POST and DELETE /{v}/{ig-user-id}/messenger_profile?platform=instagram (STORY-30-01).
func handleIGMessengerProfile(x *exchange) response {
	a, ok := x.igUserOrPage()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if a.MessagesAccessDisabled {
		return x.fail("ig/messaging/error_dm_access_disabled")
	}
	if !x.igHasMessagingScope() {
		return x.fail("missing_permission")
	}
	if platform := strings.TrimSpace(x.params.Get("platform")); platform != "" && platform != "instagram" {
		return x.fail("error_invalid_param")
	}

	prof := x.c.igMessengerProfiles[a.IGUserID]
	if prof == nil {
		prof = &igMessengerProfile{}
		x.c.igMessengerProfiles[a.IGUserID] = prof
	}

	if x.method == http.MethodDelete {
		rawFields := strings.TrimSpace(x.params.Get("fields"))
		if rawFields == "" {
			return x.fail("error_invalid_param")
		}
		var fields []string
		if err := json.Unmarshal([]byte(rawFields), &fields); err != nil || len(fields) == 0 {
			return x.fail("error_invalid_param")
		}
		for _, f := range fields {
			switch strings.TrimSpace(f) {
			case "ice_breakers":
				prof.iceBreakers = nil
			case "persistent_menu":
				prof.persistentMenu = nil
			default:
				return x.fail("error_invalid_param")
			}
		}
		return x.ok(map[string]any{"result": "success"})
	}

	// POST: persist ice_breakers and/or persistent_menu.
	if x.jsonBody == nil {
		return x.fail("error_invalid_param")
	}
	updated := false
	if rawIB, ok := x.jsonBody["ice_breakers"].([]any); ok && len(rawIB) > 0 {
		if grp, ok := rawIB[0].(map[string]any); ok {
			if ctas, ok := grp["call_to_actions"].([]any); ok {
				items := make([]map[string]any, 0, len(ctas))
				for _, item := range ctas {
					if m, ok := item.(map[string]any); ok {
						items = append(items, cloneMap(m))
					}
				}
				prof.iceBreakers = items
				updated = true
			}
		}
	}
	if rawMenu, ok := x.jsonBody["persistent_menu"].([]any); ok && len(rawMenu) > 0 {
		if grp, ok := rawMenu[0].(map[string]any); ok {
			if ctas, ok := grp["call_to_actions"].([]any); ok {
				items := make([]map[string]any, 0, len(ctas))
				for _, item := range ctas {
					if m, ok := item.(map[string]any); ok {
						items = append(items, cloneMap(m))
					}
				}
				prof.persistentMenu = items
				updated = true
			}
		}
	}
	if !updated {
		return x.fail("error_invalid_param")
	}
	return x.ok(map[string]any{"result": "success"})
}

// handleIGAudioSearch serves GET /{v}/ig_audio?audio_type={music|original_sound}&search_query=...&limit=... (STORY-30-03).
func handleIGAudioSearch(x *exchange) response {
	if x.igAcct.Profile == IGProfileIGLogin {
		return x.failGraph(http.StatusBadRequest, 10, 0, "ig_audio is not supported on Instagram Login")
	}
	audioType := strings.ToLower(strings.TrimSpace(x.params.Get("audio_type")))
	if audioType == "" {
		audioType = "music"
	}
	if audioType != "music" && audioType != "original_sound" {
		return x.fail("error_invalid_param")
	}
	limit := 10
	if rawLim := strings.TrimSpace(x.params.Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 || n > 25 {
			return x.fail("error_invalid_param")
		}
		limit = n
	}
	q := strings.ToLower(strings.TrimSpace(x.params.Get("search_query")))

	fixtures := []map[string]any{
		{
			"id":          "audio_music_1001",
			"title":       "Sunset Lofi Groove",
			"artist_name": "Metafake Beats",
			"audio_type":  "music",
			"duration_ms": 30000,
			"is_trending": true,
			"explicit":    false,
			"preview_url": "https://cdn.example.com/audio/audio_music_1001.mp3",
		},
		{
			"id":          "audio_music_1002",
			"title":       "Midnight Synthwave",
			"artist_name": "Neon Echo",
			"audio_type":  "music",
			"duration_ms": 45000,
			"is_trending": false,
			"explicit":    false,
			"preview_url": "https://cdn.example.com/audio/audio_music_1002.mp3",
		},
		{
			"id":          "audio_orig_2001",
			"title":       "Original Studio Ambience",
			"artist_name": "creator_sound",
			"audio_type":  "original_sound",
			"duration_ms": 18000,
			"is_trending": true,
			"explicit":    false,
			"preview_url": "https://cdn.example.com/audio/audio_orig_2001.mp3",
		},
	}

	data := make([]any, 0, len(fixtures))
	for _, tr := range fixtures {
		if tr["audio_type"] != audioType {
			continue
		}
		if q != "" {
			title, _ := tr["title"].(string)
			artist, _ := tr["artist_name"].(string)
			if !strings.Contains(strings.ToLower(title), q) && !strings.Contains(strings.ToLower(artist), q) {
				continue
			}
		}
		data = append(data, tr)
		if len(data) >= limit {
			break
		}
	}

	return x.ok(map[string]any{
		"data": data,
	})
}
