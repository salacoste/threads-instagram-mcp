package metafake

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// rule2027PrivateEnforce is the date from which private accounts fail /me with error_private_profile
// (keeping Wave 0 tests at testkit.T0 = 2026-12-01 unaffected while enabling STORY-03-07 AC4/AC5).
var rule2027PrivateEnforce = time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

// Meta limits the fake enforces.
const (
	maxTextRunes     = 500
	defaultListLimit = 25
	maxListLimit     = 100
)

// timestampLayout is the Graph API timestamp format ("2023-10-17T05:42:03+0000").
const timestampLayout = "2006-01-02T15:04:05-0700"

type handler func(*exchange) response

var handlers = map[string]handler{
	"me":                   handleMe,
	"threads_create":       handleCreate,
	"threads_publish":      handlePublish,
	"container_status":     handleContainerStatus,
	"threads_list":         handleList,
	"thread_get":           handleThreadGet,
	"replies":              handleReplies,
	"conversation":         handleConversation,
	"mentions":             handleMentions,
	"manage_reply":         handleManageReply,
	"delete":               handleDelete,
	"keyword_search":       handleKeywordSearch,
	"insights_media":       handleInsightsMedia,
	"insights_user":        handleInsightsUser,
	"publishing_limit":     handlePublishingLimit,
	"oauth_access_token":   handleOAuthAccessToken,
	"exchange_long_lived":  handleExchange,
	"refresh_access_token": handleRefresh,
	"debug_token":          handleDebugToken,
	"repost":               handleRepost,
	"pending_replies":      handlePendingReplies,
	"manage_pending_reply": handleManagePendingReply,
	"profile_lookup":       handleProfileLookup,
	"profile_posts":        handleProfilePosts,
	"location_search":      handleLocationSearch,
}

// handleMe serves GET /me and GET /{user-id}. The body has exactly the fixture keys, whatever fields= asks.
func handleMe(x *exchange) response {
	a := x.acct
	if x.parts[0] != "me" {
		if a = x.c.accounts[x.parts[0]]; a == nil {
			return x.fail("error_invalid_param")
		}
	}
	if a.Private && !x.now.Before(rule2027PrivateEnforce) {
		return x.fail("error_private_profile")
	}
	body := x.tmpl("me")
	set(body, "id", a.ID)
	set(body, "username", a.Handle)
	if a.Biography != "" {
		set(body, "threads_biography", a.Biography)
	}
	return x.ok(body)
}

var mediaTypes = map[string]string{"TEXT": "TEXT_POST", "IMAGE": "IMAGE", "VIDEO": "VIDEO", "CAROUSEL": "CAROUSEL_ALBUM"}

// handleCreate serves POST /{user}/threads: it creates a media container.
func handleCreate(x *exchange) response {
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	p := x.params
	if p.Get("location_id") != "" && !x.hasScope("threads_location_tagging") {
		return x.fail("missing_permission")
	}
	ct := &container{
		acct:           a.ID,
		mediaType:      strings.ToUpper(p.Get("media_type")),
		text:           p.Get("text"),
		replyTo:        p.Get("reply_to_id"),
		quote:          p.Get("quote_post_id"),
		topicTag:       p.Get("topic_tag"),
		isItem:         p.Get("is_carousel_item") == "true",
		replyApprovals: p.Get("enable_reply_approvals") == "true",
		pollAttachment: p.Get("poll_attachment"),
		gifAttachment:  p.Get("gif_attachment"),
		isGhostPost:    p.Get("is_ghost_post") == "true",
		isSpoilerMedia: p.Get("is_spoiler_media") == "true",
		textEntities:   p.Get("text_entities"),
		textAttachment: p.Get("text_attachment"),
		isMadeWithAI:   p.Get("is_made_with_ai") == "true" || p.Get("is_ai_generated") == "true",
		locationID:     p.Get("location_id"),
		replyControl:   p.Get("reply_control"),
		altText:        p.Get("alt_text"),
		linkAttachment: p.Get("link_attachment"),
	}
	if ct.isItem && ct.isMadeWithAI {
		return x.fail("error_invalid_param")
	}
	if p.Get("crossreshare_to_ig_dark_mode") == "true" && p.Get("crossreshare_to_ig") != "true" {
		return x.fail("error_invalid_param")
	}
	if _, known := mediaTypes[ct.mediaType]; !known || utf8.RuneCountInString(ct.text) > maxTextRunes {
		return x.fail("error_invalid_param")
	}
	switch ct.mediaType {
	case "IMAGE":
		ct.mediaURL = p.Get("image_url")
	case "VIDEO":
		ct.mediaURL = p.Get("video_url")
	case "CAROUSEL":
		for _, id := range strings.Split(p.Get("children"), ",") {
			if id = strings.TrimSpace(id); id != "" {
				ct.children = append(ct.children, id)
			}
		}
		for _, id := range ct.children {
			if child := x.c.containers[id]; child == nil || child.acct != a.ID || !child.isItem {
				return x.fail("error_invalid_param")
			}
		}
		if len(ct.children) < 2 {
			return x.fail("error_invalid_param")
		}
	}
	if (ct.mediaType == "IMAGE" || ct.mediaType == "VIDEO") && ct.mediaURL == "" {
		return x.fail("error_invalid_param")
	}

	switch {
	case x.fault != nil && x.fault.Kind == ContainerError:
		ct.errMessage = x.fault.Message
	case x.fault != nil && x.fault.Kind == ContainerStuck:
		ct.stuck = true
	}
	if ct.mediaURL != "" && ct.errMessage == "" {
		if !x.server {
			x.outcome = "fetch: skipped"
		} else {
			// Fetch outside the state lock: the download is real network I/O.
			x.c.mu.Unlock()
			tag := x.c.fetchMedia(x.ctx, ct.mediaType, ct.mediaURL)
			x.c.mu.Lock()
			if tag != "" {
				x.outcome = "fetch: " + tag
				ct.errMessage, _ = x.c.fx["error_container_download_failed"].body["error_message"].(string)
			}
		}
	}

	x.c.nContainer++
	ct.id = fmt.Sprintf("179%014d", x.c.nContainer)
	ct.createdAt = x.now
	x.c.containers[ct.id] = ct
	x.c.containerOrder = append(x.c.containerOrder, ct.id)

	body := x.tmpl("threads_create")
	set(body, "id", ct.id)
	return x.ok(body)
}

// fetchMedia GETs a media URL the way Meta does: no redirects, 200 only, a Content-Type that
// matches the media type. It returns "" on success or the reason tag. Called without mu.
func (c *core) fetchMedia(ctx context.Context, mediaType, rawURL string) string {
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<20))
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return "redirect"
	case resp.StatusCode != http.StatusOK:
		return "status_" + strconv.Itoa(resp.StatusCode)
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	allowed := map[string][]string{
		"IMAGE": {"image/jpeg", "image/png"},
		"VIDEO": {"video/mp4", "video/quicktime"},
	}[mediaType]
	if !slices.Contains(allowed, mt) {
		return "content_type"
	}
	return ""
}

// handlePublish serves POST /{user}/threads_publish?creation_id=X. It is idempotent per creation_id (F23).
func handlePublish(x *exchange) response {
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	ct := x.c.containers[x.params.Get("creation_id")]
	if ct == nil || ct.acct != a.ID || ct.isItem {
		return x.fail("error_invalid_param")
	}
	switch ct.status(x.now) {
	case statusPublished:
	case statusFinished:
		x.c.nPost++
		approvalStatus := ""
		if ct.replyTo != "" {
			if parent := x.c.posts[ct.replyTo]; parent != nil && parent.replyApprovals && parent.acct != a.ID {
				approvalStatus = "pending"
			}
		}
		p := &post{
			id:             fmt.Sprintf("180%014d", x.c.nPost),
			acct:           a.ID,
			shortcode:      fmt.Sprintf("MF%07d", x.c.nPost),
			text:           ct.text,
			mediaType:      mediaTypes[ct.mediaType],
			replyTo:        ct.replyTo,
			quote:          ct.quote,
			topicTag:       ct.topicTag,
			replyApprovals: ct.replyApprovals,
			approvalStatus: approvalStatus,
			pollAttachment: ct.pollAttachment,
			gifAttachment:  ct.gifAttachment,
			isGhostPost:    ct.isGhostPost,
			isSpoilerMedia: ct.isSpoilerMedia,
			textEntities:   ct.textEntities,
			textAttachment: ct.textAttachment,
			isMadeWithAI:   ct.isMadeWithAI,
			locationID:     ct.locationID,
			replyControl:   ct.replyControl,
			altText:        ct.altText,
			linkAttachment: ct.linkAttachment,
			createdAt:      x.now,
		}
		p.permalink = "https://www.threads.com/@" + a.Handle + "/post/" + p.shortcode
		x.c.addPost(p)
		ct.postID = p.id
	default:
		return x.fail("error_container_not_ready")
	}
	body := x.tmpl("threads_publish")
	set(body, "id", ct.postID)
	return x.ok(body)
}

func (c *core) addPost(p *post) {
	c.posts[p.id] = p
	c.postOrder = append(c.postOrder, p.id)
}

// handleContainerStatus serves GET /{container-id}.
func handleContainerStatus(x *exchange) response {
	ct := x.c.containers[x.parts[0]]
	if ct.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	if x.fault != nil && x.fault.Kind == ContainerError && ct.postID == "" {
		ct.errMessage = x.fault.Message
	}
	status := ct.status(x.now)
	if status == statusError {
		body := x.tmpl("error_container_download_failed")
		set(body, "id", ct.id)
		set(body, "status", status)
		set(body, "error_message", ct.errMessage)
		return x.ok(body)
	}
	body := x.tmpl("container_status")
	set(body, "id", ct.id)
	set(body, "status", status)
	return x.ok(body)
}

// livePost returns a post that exists and is not deleted.
func (x *exchange) livePost(id string) *post {
	if p := x.c.posts[id]; p != nil && !p.deleted {
		return p
	}
	return nil
}

func (c *core) hasReplies(id string) bool {
	for _, pid := range c.postOrder {
		if p := c.posts[pid]; p.replyTo == id && !p.deleted && p.approvalStatus == "" {
			return true
		}
	}
	return false
}

// rootOf follows reply_to links up to the top post.
func (c *core) rootOf(p *post) string {
	id := p.id
	for i := 0; i < 1000; i++ {
		cur := c.posts[id]
		if cur == nil || cur.replyTo == "" {
			return id
		}
		id = cur.replyTo
	}
	return id
}

// renderPost fills a post item template from state. Keys the template lacks are never added;
// keys with no value in state are dropped.
func (c *core) renderPost(tmpl map[string]any, p *post) map[string]any {
	m := cloneMap(tmpl)
	handle := p.authorHandle
	if a := c.accounts[p.acct]; a != nil {
		handle = a.Handle
	}
	set(m, "id", p.id)
	set(m, "media_product_type", "THREADS")
	set(m, "media_type", p.mediaType)
	set(m, "permalink", p.permalink)
	set(m, "username", handle)
	set(m, "timestamp", p.createdAt.Format(timestampLayout))
	set(m, "shortcode", p.shortcode)
	set(m, "is_quote_post", p.quote != "")
	set(m, "is_reply", p.replyTo != "")
	set(m, "has_replies", c.hasReplies(p.id))
	if o := obj(m, "owner"); o != nil {
		set(o, "id", p.acct)
	}
	if p.text == "" {
		delete(m, "text")
	} else {
		set(m, "text", p.text)
	}
	if p.topicTag == "" {
		delete(m, "topic_tag")
	} else {
		set(m, "topic_tag", p.topicTag)
	}
	if _, ok := m["hide_status"]; ok {
		m["hide_status"] = map[bool]string{true: "HIDDEN", false: "NOT_HUSHED"}[p.hidden]
	}
	if _, ok := m["reply_approval_status"]; ok {
		if p.approvalStatus != "" {
			m["reply_approval_status"] = strings.ToUpper(p.approvalStatus)
		} else {
			delete(m, "reply_approval_status")
		}
	}
	if p.replyTo == "" {
		delete(m, "replied_to")
		delete(m, "root_post")
	} else {
		if o := obj(m, "replied_to"); o != nil {
			set(o, "id", p.replyTo)
		}
		if o := obj(m, "root_post"); o != nil {
			set(o, "id", c.rootOf(p))
		}
	}
	return m
}

// page renders a list body from a list fixture: one item per post, limit/after/before cursors.
func (x *exchange) page(fixtureName string, ps []*post) response {
	body := x.tmpl(fixtureName)
	item := firstItem(body)
	if before := x.params.Get("before"); before != "" {
		if i := slices.IndexFunc(ps, func(p *post) bool { return p.id == before }); i >= 0 {
			ps = ps[:i]
		}
	}
	if after := x.params.Get("after"); after != "" {
		if i := slices.IndexFunc(ps, func(p *post) bool { return p.id == after }); i >= 0 {
			ps = ps[i+1:]
		}
	}
	limit := defaultListLimit
	if n, err := strconv.Atoi(x.params.Get("limit")); err == nil && n > 0 {
		limit = min(n, maxListLimit)
	}
	hasMore := len(ps) > limit
	if hasMore {
		ps = ps[:limit]
	}
	data := make([]any, 0, len(ps))
	for _, p := range ps {
		data = append(data, x.c.renderPost(item, p))
	}
	body["data"] = data
	if paging := obj(body, "paging"); paging != nil {
		if len(ps) == 0 {
			delete(body, "paging")
		} else if cur := obj(paging, "cursors"); cur != nil {
			set(cur, "before", ps[0].id)
			if hasMore {
				set(cur, "after", ps[len(ps)-1].id)
			} else {
				delete(cur, "after")
			}
		}
	}
	return x.ok(body)
}

func parseTimeParam(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	if sec, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Unix(sec, 0).UTC(), true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

// handleList serves GET /{user}/threads: the account's posts, newest first, with optional since/until.
func handleList(x *exchange) response {
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	since, hasSince := parseTimeParam(x.params.Get("since"))
	until, hasUntil := parseTimeParam(x.params.Get("until"))
	var ps []*post
	for i := len(x.c.postOrder) - 1; i >= 0; i-- {
		p := x.c.posts[x.c.postOrder[i]]
		if p.acct != a.ID || p.deleted || p.replyTo != "" {
			continue
		}
		if hasSince && p.createdAt.Before(since) {
			continue
		}
		if hasUntil && p.createdAt.After(until) {
			continue
		}
		ps = append(ps, p)
	}
	return x.page("threads_list", ps)
}

// handleThreadGet serves GET /{post-id}, as well as single-segment discovery endpoints
// (profile_lookup, profile_posts, location_search, and location IDs) when routed via thread_get.
func handleThreadGet(x *exchange) response {
	switch x.parts[0] {
	case "profile_lookup":
		return handleProfileLookup(x)
	case "profile_posts":
		return handleProfilePosts(x)
	case "location_search":
		return handleLocationSearch(x)
	}
	p := x.livePost(x.parts[0])
	if p == nil {
		if locResp, ok := handleLocationGet(x); ok {
			return locResp
		}
		return x.failGraph(http.StatusNotFound, 100, 33, "Unsupported get request. Object with ID does not exist.")
	}
	return x.ok(x.c.renderPost(x.tmpl("thread_get"), p))
}

// handleProfileLookup serves GET /profile_lookup?username=... (FR-210).
func handleProfileLookup(x *exchange) response {
	u := strings.TrimPrefix(strings.TrimSpace(x.params.Get("username")), "@")
	if u == "" {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("profile_lookup")
	set(body, "username", u)
	for _, id := range x.c.accountOrder {
		if a := x.c.accounts[id]; a != nil && strings.EqualFold(a.Handle, u) {
			set(body, "username", a.Handle)
			if a.Biography != "" {
				set(body, "biography", a.Biography)
			}
			if a.Followers > 0 {
				set(body, "follower_count", a.Followers)
			}
			break
		}
	}
	return x.ok(body)
}

// handleProfilePosts serves GET /profile_posts?username=... (FR-210).
func handleProfilePosts(x *exchange) response {
	u := strings.TrimPrefix(strings.TrimSpace(x.params.Get("username")), "@")
	if u == "" {
		return x.fail("error_invalid_param")
	}
	var ps []*post
	for i := len(x.c.postOrder) - 1; i >= 0; i-- {
		p := x.c.posts[x.c.postOrder[i]]
		if p.deleted || p.replyTo != "" {
			continue
		}
		handle := p.authorHandle
		if a := x.c.accounts[p.acct]; a != nil {
			handle = a.Handle
		}
		if strings.EqualFold(handle, u) {
			ps = append(ps, p)
		}
	}
	return x.page("threads_list", ps)
}

// handleLocationSearch serves GET /location_search?q=... or ?query=... or ?latitude=&longitude= (FR-211).
func handleLocationSearch(x *exchange) response {
	q := strings.TrimSpace(x.params.Get("q"))
	if q == "" {
		q = strings.TrimSpace(x.params.Get("query"))
	}
	lat := strings.TrimSpace(x.params.Get("latitude"))
	lng := strings.TrimSpace(x.params.Get("longitude"))
	if q == "" && (lat == "" || lng == "") {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("location_search")
	if q != "" {
		rawItems, _ := body["data"].([]any)
		filtered := make([]any, 0, len(rawItems))
		lowerQ := strings.ToLower(q)
		for _, it := range rawItems {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			city, _ := m["city"].(string)
			country, _ := m["country"].(string)
			if strings.Contains(strings.ToLower(name), lowerQ) ||
				strings.Contains(strings.ToLower(city), lowerQ) ||
				strings.Contains(strings.ToLower(country), lowerQ) {
				filtered = append(filtered, m)
			}
		}
		body["data"] = filtered
	}
	return x.ok(body)
}

// handleLocationGet serves GET /{location_id} when the ID matches a fixture location (FR-211).
func handleLocationGet(x *exchange) (response, bool) {
	fx := x.c.fx["location_search"]
	if fx == nil {
		return response{}, false
	}
	rawItems, _ := fx.body["data"].([]any)
	for _, it := range rawItems {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := m["id"].(string); id == x.parts[0] {
			return x.ok(cloneMap(m)), true
		}
	}
	return response{}, false
}

// handleReplies serves GET /{post-id}/replies: direct replies, oldest first.
func handleReplies(x *exchange) response {
	root := x.livePost(x.parts[0])
	if root == nil {
		return x.fail("error_invalid_param")
	}
	var ps []*post
	for _, id := range x.c.postOrder {
		if p := x.c.posts[id]; p.replyTo == root.id && !p.deleted && p.approvalStatus == "" {
			ps = append(ps, p)
		}
	}
	return x.page("replies", ps)
}

// handleConversation serves GET /{post-id}/conversation: every reply below the post, depth first.
func handleConversation(x *exchange) response {
	root := x.livePost(x.parts[0])
	if root == nil {
		return x.fail("error_invalid_param")
	}
	var ps []*post
	var walk func(id string)
	walk = func(id string) {
		for _, pid := range x.c.postOrder {
			if p := x.c.posts[pid]; p.replyTo == id && !p.deleted && p.approvalStatus == "" {
				ps = append(ps, p)
				walk(p.id)
			}
		}
	}
	walk(root.id)
	return x.page("conversation", ps)
}

// handleMentions serves GET /{user}/mentions. Requires threads_manage_mentions scope.
func handleMentions(x *exchange) response {
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	if !x.hasScope("threads_manage_mentions") {
		return x.failGraph(http.StatusForbidden, 10, 0, "Missing required permission: threads_manage_mentions")
	}
	ps := x.c.mentions[a.ID]
	if len(ps) == 0 {
		body := x.tmpl("mentions")
		body["data"] = []any{}
		return x.ok(body)
	}
	return x.page("mentions", ps)
}

// handleManageReply serves POST /{reply-id}/manage_reply?hide=true|false.
func handleManageReply(x *exchange) response {
	if !x.hasScope("threads_manage_replies") {
		return x.fail("missing_permission")
	}
	p := x.livePost(x.parts[0])
	if p == nil || p.replyTo == "" {
		return x.fail("error_invalid_param")
	}
	if root := x.c.posts[x.c.rootOf(p)]; root == nil || root.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	switch x.params.Get("hide") {
	case "true":
		p.hidden = true
	case "false":
		p.hidden = false
	default:
		return x.fail("error_invalid_param")
	}
	return x.ok(x.tmpl("manage_reply"))
}

// handleRepost serves POST /{post-id}/repost. Idempotent per (account, post):
// returns the existing repost ID if already reposted. Counts toward posts publishing_limit.
func handleRepost(x *exchange) response {
	target := x.livePost(x.parts[0])
	if target == nil {
		return x.fail("error_invalid_param")
	}
	key := repostKey{acct: x.acct.ID, postID: target.id}
	if existingID, ok := x.c.reposts[key]; ok {
		if existing := x.c.posts[existingID]; existing != nil && !existing.deleted {
			body := x.tmpl("repost")
			set(body, "id", existingID)
			return x.ok(body)
		}
	}
	x.c.nPost++
	p := &post{
		id:             fmt.Sprintf("180%014d", x.c.nPost),
		acct:           x.acct.ID,
		shortcode:      fmt.Sprintf("MF%07d", x.c.nPost),
		text:           target.text,
		mediaType:      "REPOST_FACADE",
		repostedPostID: target.id,
		createdAt:      x.now,
	}
	p.permalink = "https://www.threads.com/@" + x.acct.Handle + "/post/" + p.shortcode
	x.c.addPost(p)
	x.c.reposts[key] = p.id
	body := x.tmpl("repost")
	set(body, "id", p.id)
	return x.ok(body)
}

// handlePendingReplies serves GET /{post-id}/pending_replies.
func handlePendingReplies(x *exchange) response {
	if !x.hasScope("threads_manage_replies") {
		return x.fail("missing_permission")
	}
	root := x.livePost(x.parts[0])
	if root == nil || root.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	wantStatus := strings.ToLower(x.params.Get("approval_status"))
	if wantStatus == "" {
		wantStatus = strings.ToLower(x.params.Get("status"))
	}
	if wantStatus == "" {
		wantStatus = "pending"
	}
	if wantStatus != "pending" && wantStatus != "ignored" {
		return x.fail("error_invalid_param")
	}
	var ps []*post
	for _, id := range x.c.postOrder {
		if p := x.c.posts[id]; p.replyTo == root.id && !p.deleted && p.approvalStatus == wantStatus {
			ps = append(ps, p)
		}
	}
	return x.page("pending_replies", ps)
}

// handleManagePendingReply serves POST /{reply-id}/manage_pending_reply?approve=true|false.
func handleManagePendingReply(x *exchange) response {
	if !x.hasScope("threads_manage_replies") {
		return x.fail("missing_permission")
	}
	p := x.livePost(x.parts[0])
	if p == nil || p.replyTo == "" || p.approvalStatus == "" {
		return x.fail("pending_reply_not_found")
	}
	if root := x.c.posts[x.c.rootOf(p)]; root == nil || root.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	switch x.params.Get("approve") {
	case "true":
		p.approvalStatus = ""
	case "false":
		if p.approvalStatus == "ignored" {
			return x.fail("pending_reply_not_found")
		}
		p.approvalStatus = "ignored"
	default:
		return x.fail("error_invalid_param")
	}
	return x.ok(x.tmpl("manage_pending_reply"))
}

// handleDelete serves DELETE /{post-id}.
func handleDelete(x *exchange) response {
	p := x.livePost(x.parts[0])
	if p == nil || p.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	p.deleted = true
	x.c.deletes = append(x.c.deletes, deletion{acct: p.acct, at: x.now})
	body := x.tmpl("delete")
	set(body, "deleted_id", p.id)
	return x.ok(body)
}

// handleKeywordSearch serves GET /keyword_search?q=. It needs the account's keyword-search capability.
func handleKeywordSearch(x *exchange) response {
	q := strings.ToLower(x.params.Get("q"))
	if !x.acct.KeywordSearch || !x.hasScope("threads_keyword_search") || q == "" {
		return x.fail("error_invalid_param")
	}
	body := x.tmpl("keyword_search")
	item := firstItem(body)
	data := []any{}
	for i := len(x.c.postOrder) - 1; i >= 0; i-- {
		p := x.c.posts[x.c.postOrder[i]]
		if !p.deleted && strings.Contains(strings.ToLower(p.text), q) {
			data = append(data, x.c.renderPost(item, p))
		}
	}
	body["data"] = data
	return x.ok(body)
}

// metricItems renders the metric items of an insights fixture for subject id. Requested metrics the
// fixture lacks are built from the first item's shape. value(name) gives each metric's number.
func (x *exchange) metricItems(fixtureName, subject string, value func(string) int) response {
	body := x.tmpl(fixtureName)
	items, _ := body["data"].([]any)
	byName := map[string]map[string]any{}
	var names []string
	for _, it := range items {
		m, _ := it.(map[string]any)
		n, _ := m["name"].(string)
		byName[n] = m
		names = append(names, n)
	}
	if req := x.params.Get("metric"); req != "" {
		names = nil
		for _, n := range strings.Split(req, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	data := make([]any, 0, len(names))
	for _, n := range names {
		m := byName[n]
		if m == nil {
			if len(items) == 0 {
				continue
			}
			m = cloneMap(items[0].(map[string]any))
			set(m, "name", n)
			set(m, "title", n)
			set(m, "description", n)
		} else {
			m = cloneMap(m)
		}
		period, _ := m["period"].(string)
		set(m, "id", subject+"/insights/"+n+"/"+period)
		v := value(n)
		if vs, ok := m["values"].([]any); ok && len(vs) > 0 {
			m["values"] = []any{map[string]any{"value": v}}
		}
		if tv := obj(m, "total_value"); tv != nil {
			set(tv, "value", v)
		}
		data = append(data, m)
	}
	body["data"] = data
	return x.ok(body)
}

// handleInsightsMedia serves GET /{post-id}/insights. Only replies are tracked; other metrics are 0.
func handleInsightsMedia(x *exchange) response {
	if !x.hasScope("threads_manage_insights") {
		return x.failGraph(http.StatusForbidden, 10, 0, "Missing required permission: threads_manage_insights")
	}
	p := x.livePost(x.parts[0])
	if p == nil || p.acct != x.acct.ID {
		return x.fail("error_invalid_param")
	}
	return x.metricItems("insights_media", p.id, func(name string) int {
		if name != "replies" {
			return 0
		}
		n := 0
		for _, id := range x.c.postOrder {
			if q := x.c.posts[id]; q.replyTo == p.id && !q.deleted && q.approvalStatus == "" {
				n++
			}
		}
		return n
	})
}

// handleInsightsUser serves GET /{user}/threads_insights. followers_count is the seeded follower count.
func handleInsightsUser(x *exchange) response {
	if !x.hasScope("threads_manage_insights") {
		return x.failGraph(http.StatusForbidden, 10, 0, "Missing required permission: threads_manage_insights")
	}
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	return x.metricItems("insights_user", a.ID, func(name string) int {
		if name == "followers_count" {
			return a.Followers
		}
		return 0
	})
}

// handlePublishingLimit serves GET /{user}/threads_publishing_limit with rolling 24 h counters.
func handlePublishingLimit(x *exchange) response {
	a, ok := x.user()
	if !ok {
		return x.fail("error_invalid_param")
	}
	posts, replies, deletes := 0, 0, 0
	for _, id := range x.c.postOrder {
		p := x.c.posts[id]
		if p.acct != a.ID || x.now.Sub(p.createdAt) >= quotaWindow || p.createdAt.After(x.now) {
			continue
		}
		if p.replyTo != "" {
			replies++
		} else {
			posts++
		}
	}
	for _, d := range x.c.deletes {
		if d.acct == a.ID && x.now.Sub(d.at) < quotaWindow {
			deletes++
		}
	}
	body := x.tmpl("publishing_limit")
	data, _ := body["data"].([]any)
	for _, it := range data {
		row, _ := it.(map[string]any)
		set(row, "quota_usage", posts)
		set(row, "reply_quota_usage", replies)
		set(row, "delete_quota_usage", deletes)
		set(row, "location_search_quota_usage", 0)
	}
	return x.ok(body)
}

// handleExchange serves GET /access_token?grant_type=th_exchange_token: issues a distinct long-lived token.
func handleExchange(x *exchange) response {
	if x.params.Get("grant_type") != "th_exchange_token" {
		return x.fail("error_invalid_param")
	}
	x.c.nToken++
	longVal := fmt.Sprintf("mf_long_tok_%04d", x.c.nToken)
	var scopes []string
	if x.tok.scopes != nil {
		scopes = append([]string{}, x.tok.scopes...)
	}
	lt := &token{
		acct:           x.tok.acct,
		scopes:         scopes,
		shortLived:     false,
		expiresAt:      x.now.Add(x.c.tokenLifetime()),
		grantExpiresAt: x.now.Add(90 * 24 * time.Hour),
	}
	x.c.tokens[longVal] = lt
	body := x.tmpl("exchange_long_lived")
	set(body, "access_token", longVal)
	set(body, "expires_in", int64(x.c.tokenLifetime().Seconds()))
	return x.ok(body)
}

// handleRefresh serves GET /refresh_access_token?grant_type=th_refresh_token. It accepts a token marked
// expired by a TokenExpired fault, clears the mark and extends the expiry.
func handleRefresh(x *exchange) response {
	if x.params.Get("grant_type") != "th_refresh_token" {
		return x.fail("error_invalid_param")
	}
	return x.tokenBody("refresh_access_token")
}

func (x *exchange) tokenBody(fixtureName string) response {
	x.tok.expired = false
	x.tok.expiresAt = x.now.Add(x.c.tokenLifetime())
	body := x.tmpl(fixtureName)
	set(body, "access_token", x.tokenValue)
	set(body, "expires_in", int64(x.c.tokenLifetime().Seconds()))
	return x.ok(body)
}
