package mcpserver

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
)

const (
	defaultReadLimit         = 25
	maxReadLimit             = 100
	defaultProfilePostsLimit = 10
	maxProfilePostsLimit     = 50
	demographicsMinFollowers = 100
)

var threadsUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9._]{1,30}$`)

var allowedGetPostFields = map[string]bool{
	"id":                  true,
	"media_product_type":  true,
	"media_type":          true,
	"media_url":           true,
	"permalink":           true,
	"owner":               true,
	"username":            true,
	"text":                true,
	"timestamp":           true,
	"shortcode":           true,
	"thumbnail_url":       true,
	"children":            true,
	"is_quote_post":       true,
	"quoted_post":         true,
	"reposted_post":       true,
	"alt_text":            true,
	"link_attachment_url": true,
	"has_replies":         true,
	"reply_audience":      true,
	"topic_tag":           true,
}

var (
	defaultPostInsightMetrics = []string{
		"views", "likes", "replies", "reposts", "quotes", "shares",
	}
	allowedPostInsightMetrics = map[string]bool{
		"views":   true,
		"likes":   true,
		"replies": true,
		"reposts": true,
		"quotes":  true,
		"shares":  true,
	}
	defaultProfileInsightMetrics = []string{
		"views", "likes", "replies", "reposts", "quotes", "clicks", "followers_count", "follower_demographics",
	}
	allowedProfileInsightMetrics = map[string]bool{
		"views":                 true,
		"likes":                 true,
		"replies":               true,
		"reposts":               true,
		"quotes":                true,
		"clicks":                true,
		"followers_count":       true,
		"follower_demographics": true,
	}
	allowedInsightBreakdowns = map[string]bool{
		"country": true,
		"city":    true,
		"age":     true,
		"gender":  true,
	}
)

func (s *Server) withThreadsAccount(
	ctx context.Context,
	accountArg string,
	requiredScope string,
	fn func(ctx context.Context, api threads.ThreadsAPI, ref domain.AccountRef, tok accounts.Token) error,
) (domain.AccountRef, error) {
	if s.opts.Accounts == nil || s.opts.Threads == nil {
		return domain.AccountRef{}, errs.New(errs.CodeUnavailable, "threads client or accounts registry is not configured")
	}
	api := s.opts.Threads
	principal := callMetaFrom(ctx).principal
	ref, err := s.opts.Accounts.ResolvePlatform(ctx, principal, accounts.PlatformThreads, accountArg)
	if err != nil {
		return domain.AccountRef{}, err
	}
	err = s.opts.Accounts.Use(ctx, principal, ref, func(ctx context.Context, tok accounts.Token) error {
		if requiredScope != "" && !hasScope(tok.Scopes, requiredScope) {
			return errs.New(
				errs.CodeMissingScope,
				fmt.Sprintf("account @%s is missing required scope %s", ref.Handle, requiredScope),
				errs.WithDetails{"scope": requiredScope},
				errs.WithHint(fmt.Sprintf("Reconnect @%s with accounts_connect and grant the %s permission.", ref.Handle, requiredScope)),
			)
		}
		return fn(ctx, api, ref, tok)
	})
	if err != nil {
		return domain.AccountRef{}, err
	}
	return ref, nil
}

func hasScope(granted []string, want string) bool {
	for _, sc := range granted {
		if strings.EqualFold(strings.TrimSpace(sc), want) {
			return true
		}
	}
	return false
}

func validateReadLimit(raw *int) (int, error) {
	if raw == nil {
		return defaultReadLimit, nil
	}
	if *raw < 1 || *raw > maxReadLimit {
		return 0, errs.InvalidArgument("limit", fmt.Sprintf("limit must be between 1 and %d", maxReadLimit))
	}
	return *raw, nil
}

// ---- threads_me ----------------------------------------------------------------------

type threadsMeArgs struct {
	Account string `json:"account"`
}

func (s *Server) handleThreadsMe(ctx context.Context, call Call) (Reply, error) {
	var args threadsMeArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	var profile threads.Profile
	if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		p, err := api.Me(ctx, tok.Value)
		if err != nil {
			return err
		}
		profile = p
		return nil
	}); err != nil {
		return nil, err
	}

	out, text := buildProfileView(profile)
	return Result{
		Text:       text,
		Structured: out,
	}, nil
}

// ---- threads_list_posts --------------------------------------------------------------

type threadsListPostsArgs struct {
	Account string `json:"account"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
	Since   string `json:"since"`
	Until   string `json:"until"`
	Format  string `json:"format"`
}

type postsListOutput struct {
	Posts      []postView `json:"posts"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

func (s *Server) handleThreadsListPosts(ctx context.Context, call Call) (Reply, error) {
	var args threadsListPostsArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}
	limit, err := validateReadLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	since, err := parseRFC3339Arg("since", args.Since)
	if err != nil {
		return nil, err
	}
	until, err := parseRFC3339Arg("until", args.Until)
	if err != nil {
		return nil, err
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return nil, errs.InvalidArgument("since", "since must not be after until")
	}

	var page threads.PostPage
	if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, ref domain.AccountRef, tok accounts.Token) error {
		p, err := api.ListPosts(ctx, tok.Value, ref.MetaUserID, threads.ListPostsOptions{
			Limit:  limit,
			Cursor: args.Cursor,
			Since:  since,
			Until:  until,
		})
		if err != nil {
			return err
		}
		page = p
		return nil
	}); err != nil {
		return nil, err
	}

	views := make([]postView, 0, len(page.Posts))
	for _, p := range page.Posts {
		views = append(views, buildPostView(p, nil))
	}
	out := postsListOutput{
		Posts:      views,
		NextCursor: page.NextCursor,
	}
	text := formatPostsText(views, page.NextCursor)
	if format == string(FormatCompact) {
		compactItems := make([]CompactPostItem, 0, len(views))
		for _, v := range views {
			compactItems = append(compactItems, CompactPostItem{
				ID:        v.ID,
				Timestamp: v.Timestamp,
				MediaType: v.MediaType,
				Username:  v.Untrusted.Username,
				Text:      v.Untrusted.Text,
				Permalink: v.Permalink,
			})
		}
		text = FormatCompactThreadsPosts(compactItems, page.NextCursor)
	}
	return Result{
		Text:       text,
		Structured: out,
	}, nil
}

// ---- threads_get_post ----------------------------------------------------------------

type threadsGetPostArgs struct {
	PostID  string   `json:"post_id"`
	Fields  []string `json:"fields"`
	Account string   `json:"account"`
}

func (s *Server) handleThreadsGetPost(ctx context.Context, call Call) (Reply, error) {
	var args threadsGetPostArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	postID := strings.TrimSpace(args.PostID)
	if postID == "" {
		return nil, errs.InvalidArgument("post_id", "post_id is required")
	}

	var reqFields []string
	var fieldFilter map[string]bool
	if len(args.Fields) > 0 {
		fieldFilter = map[string]bool{"id": true}
		seen := map[string]bool{"id": true}
		reqFields = append(reqFields, "id")
		for i, raw := range args.Fields {
			f := strings.TrimSpace(raw)
			if !allowedGetPostFields[f] {
				return nil, errs.InvalidArgument(fmt.Sprintf("fields[%d]", i), fmt.Sprintf("unknown post field %q", raw))
			}
			fieldFilter[f] = true
			if !seen[f] {
				seen[f] = true
				reqFields = append(reqFields, f)
			}
		}
	}

	var post threads.Post
	if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		p, err := api.GetPost(ctx, tok.Value, postID, reqFields)
		if err != nil {
			return err
		}
		post = p
		return nil
	}); err != nil {
		return nil, err
	}

	view := buildPostView(post, fieldFilter)
	return Result{
		Text:       formatPostsText([]postView{view}, ""),
		Structured: view,
	}, nil
}

// ---- threads_list_replies ------------------------------------------------------------

type threadsListRepliesArgs struct {
	PostID  string `json:"post_id"`
	Mode    string `json:"mode"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
	Account string `json:"account"`
	Format  string `json:"format"`
}

type repliesListOutput struct {
	Replies    []replyView `json:"replies"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

func (s *Server) handleThreadsListReplies(ctx context.Context, call Call) (Reply, error) {
	var args threadsListRepliesArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	format, err := ParseFormatArg(args.Format)
	if err != nil {
		return nil, err
	}
	postID := strings.TrimSpace(args.PostID)
	if postID == "" {
		return nil, errs.InvalidArgument("post_id", "post_id is required")
	}

	mode := strings.TrimSpace(args.Mode)
	if mode == "" {
		mode = "replies"
	}
	if mode != "replies" && mode != "direct" && mode != "conversation" {
		return nil, errs.InvalidArgument("mode", "mode must be replies, direct, or conversation")
	}

	limit, err := validateReadLimit(args.Limit)
	if err != nil {
		return nil, err
	}

	var page threads.ReplyPage
	if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		opts := threads.PageOptions{
			Limit:  limit,
			Cursor: args.Cursor,
		}
		var callErr error
		if mode == "conversation" {
			page, callErr = api.Conversation(ctx, tok.Value, postID, opts)
		} else {
			page, callErr = api.Replies(ctx, tok.Value, postID, opts)
		}
		return callErr
	}); err != nil {
		return nil, err
	}

	views := make([]replyView, 0, len(page.Replies))
	for _, r := range page.Replies {
		views = append(views, buildReplyView(r))
	}
	out := repliesListOutput{
		Replies:    views,
		NextCursor: page.NextCursor,
	}
	text := formatRepliesText(views, page.NextCursor)
	if format == string(FormatCompact) {
		compactItems := make([]CompactReplyItem, 0, len(views))
		for _, v := range views {
			compactItems = append(compactItems, CompactReplyItem{
				ID:          v.ID,
				Timestamp:   v.Timestamp,
				RepliedToID: v.RepliedToID,
				HideStatus:  v.HideStatus,
				Username:    v.Untrusted.Username,
				Text:        v.Untrusted.Text,
			})
		}
		text = FormatCompactThreadsReplies(compactItems, page.NextCursor)
	}
	return Result{
		Text:       text,
		Structured: out,
	}, nil
}

// ---- threads_list_mentions -----------------------------------------------------------

type threadsListMentionsArgs struct {
	Account string `json:"account"`
	Limit   *int   `json:"limit"`
	Cursor  string `json:"cursor"`
}

func (s *Server) handleThreadsListMentions(ctx context.Context, call Call) (Reply, error) {
	var args threadsListMentionsArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}
	limit, err := validateReadLimit(args.Limit)
	if err != nil {
		return nil, err
	}

	var page threads.PostPage
	if _, err := s.withThreadsAccount(ctx, args.Account, accounts.ScopeThreadsManageMentions, func(ctx context.Context, api threads.ThreadsAPI, ref domain.AccountRef, tok accounts.Token) error {
		p, err := api.Mentions(ctx, tok.Value, ref.MetaUserID, threads.PageOptions{
			Limit:  limit,
			Cursor: args.Cursor,
		})
		if err != nil {
			return err
		}
		page = p
		return nil
	}); err != nil {
		return nil, err
	}

	views := make([]postView, 0, len(page.Posts))
	for _, p := range page.Posts {
		views = append(views, buildPostView(p, nil))
	}
	out := postsListOutput{
		Posts:      views,
		NextCursor: page.NextCursor,
	}
	return Result{
		Text:       formatPostsText(views, page.NextCursor),
		Structured: out,
	}, nil
}

// ---- threads_search ------------------------------------------------------------------

type threadsSearchArgs struct {
	Q              string `json:"q"`
	SearchType     string `json:"search_type"`
	SearchMode     string `json:"search_mode"`
	MediaType      string `json:"media_type"`
	Since          string `json:"since"`
	Until          string `json:"until"`
	AuthorUsername string `json:"author_username"`
	Limit          *int   `json:"limit"`
	Cursor         string `json:"cursor"`
	Account        string `json:"account"`
}

type threadsSearchOutput struct {
	Posts        []postView `json:"posts"`
	NextCursor   string     `json:"next_cursor,omitempty"`
	ScopeLimited string     `json:"scope_limited,omitempty"`
	Hint         string     `json:"hint,omitempty"`
}

func (s *Server) handleThreadsSearch(ctx context.Context, call Call) (Reply, error) {
	var args threadsSearchArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	q := strings.TrimSpace(args.Q)
	if q == "" {
		return nil, errs.InvalidArgument("q", "q is required")
	}

	searchType := strings.TrimSpace(args.SearchType)
	if searchType == "" {
		searchType = "TOP"
	}
	if searchType != "TOP" && searchType != "RECENT" {
		return nil, errs.InvalidArgument("search_type", "search_type must be TOP or RECENT")
	}

	searchMode := strings.TrimSpace(args.SearchMode)
	if searchMode == "" {
		searchMode = "KEYWORD"
	}
	if searchMode != "KEYWORD" && searchMode != "TAG" {
		return nil, errs.InvalidArgument("search_mode", "search_mode must be KEYWORD or TAG")
	}

	mediaType := strings.TrimSpace(args.MediaType)
	if mediaType != "" && mediaType != "TEXT" && mediaType != "IMAGE" && mediaType != "VIDEO" {
		return nil, errs.InvalidArgument("media_type", "media_type must be TEXT, IMAGE, or VIDEO")
	}

	since, err := parseRFC3339Arg("since", args.Since)
	if err != nil {
		return nil, err
	}
	until, err := parseRFC3339Arg("until", args.Until)
	if err != nil {
		return nil, err
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return nil, errs.InvalidArgument("since", "since must not be after until")
	}

	author := strings.TrimSpace(args.AuthorUsername)
	if author != "" {
		if strings.Contains(author, "@") || utf8.RuneCountInString(author) > 30 {
			return nil, errs.InvalidArgument("author_username", "author_username must omit '@' and be at most 30 characters")
		}
	}

	limit, err := validateReadLimit(args.Limit)
	if err != nil {
		return nil, err
	}

	var (
		page            threads.PostPage
		hasKeywordScope bool
	)
	ref, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		hasKeywordScope = hasScope(tok.Scopes, accounts.ScopeThreadsKeywordSearch)
		p, err := api.KeywordSearch(ctx, tok.Value, threads.SearchOptions{
			Query:          q,
			SearchType:     searchType,
			SearchMode:     searchMode,
			MediaType:      mediaType,
			Since:          since,
			Until:          until,
			AuthorUsername: author,
			Limit:          limit,
			Cursor:         args.Cursor,
		})
		if err != nil {
			return err
		}
		page = p
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Count only successful 2xx searches in the rolling 24h keyword_search bucket (STORY-04-05 AC5).
	if s.opts.Quota != nil {
		if recErr := s.opts.Quota.Record(ctx, ref.ID, domain.BucketKeywordSearch); recErr != nil {
			return nil, recErr
		}
	}

	views := make([]postView, 0, len(page.Posts))
	for _, p := range page.Posts {
		views = append(views, buildPostView(p, nil))
	}
	out := threadsSearchOutput{
		Posts:      views,
		NextCursor: page.NextCursor,
	}
	if !hasKeywordScope {
		out.ScopeLimited = "own_posts_only"
		out.Hint = "Results are limited to your own posts because the account lacks the threads_keyword_search scope. Reconnect with accounts_connect to grant threads_keyword_search."
	} else if searchMode == "KEYWORD" && len(page.Posts) >= 2 && !strings.EqualFold(author, ref.Handle) {
		allSelf := true
		for _, p := range page.Posts {
			if p.Username == "" || !strings.EqualFold(p.Username, ref.Handle) {
				allSelf = false
				break
			}
		}
		if allSelf {
			out.ScopeLimited = "self_only_suspected"
			out.Hint = "All returned posts belong to your own account. Meta silently narrows KEYWORD search to your own posts when the app lacks Advanced Access for threads_keyword_search; request Advanced Access in Meta App Review to search public posts."
		}
	}

	return Result{
		Text:       formatPostsText(views, page.NextCursor),
		Structured: out,
	}, nil
}

// ---- threads_get_insights ------------------------------------------------------------

type threadsGetInsightsArgs struct {
	Target    string   `json:"target"`
	PostID    string   `json:"post_id"`
	Metrics   []string `json:"metrics"`
	Breakdown string   `json:"breakdown"`
	Since     string   `json:"since"`
	Until     string   `json:"until"`
	Account   string   `json:"account"`
}

type threadsGetInsightsOutput struct {
	Target  string                  `json:"target"`
	PostID  string                  `json:"post_id,omitempty"`
	Account string                  `json:"account,omitempty"`
	Metrics []threads.InsightMetric `json:"metrics"`
	Hint    string                  `json:"hint,omitempty"`
}

func (s *Server) handleThreadsGetInsights(ctx context.Context, call Call) (Reply, error) {
	var args threadsGetInsightsArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	target := strings.TrimSpace(args.Target)
	if target != "post" && target != "profile" {
		return nil, errs.InvalidArgument("target", "target must be post or profile")
	}

	postID := strings.TrimSpace(args.PostID)
	if target == "post" && postID == "" {
		return nil, errs.InvalidArgument("post_id", "post_id is required when target is post")
	}

	since, err := parseRFC3339Arg("since", args.Since)
	if err != nil {
		return nil, err
	}
	until, err := parseRFC3339Arg("until", args.Until)
	if err != nil {
		return nil, err
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return nil, errs.InvalidArgument("since", "since must not be after until")
	}

	var allowed map[string]bool
	var defaults []string
	if target == "post" {
		allowed = allowedPostInsightMetrics
		defaults = defaultPostInsightMetrics
	} else {
		allowed = allowedProfileInsightMetrics
		defaults = defaultProfileInsightMetrics
	}

	metrics := make([]string, 0, len(defaults))
	if len(args.Metrics) == 0 {
		metrics = append(metrics, defaults...)
	} else {
		seen := make(map[string]bool, len(args.Metrics))
		for i, raw := range args.Metrics {
			m := strings.TrimSpace(raw)
			if !allowed[m] {
				return nil, errs.InvalidArgument(fmt.Sprintf("metrics[%d]", i), fmt.Sprintf("unknown %s insight metric %q", target, raw))
			}
			if !seen[m] {
				seen[m] = true
				metrics = append(metrics, m)
			}
		}
	}

	wantsDemographics := false
	for _, m := range metrics {
		if m == "follower_demographics" {
			wantsDemographics = true
			break
		}
	}

	breakdown := strings.TrimSpace(args.Breakdown)
	if breakdown != "" {
		if !allowedInsightBreakdowns[breakdown] {
			return nil, errs.InvalidArgument("breakdown", "breakdown must be country, city, age, or gender")
		}
		if target != "profile" || !wantsDemographics {
			return nil, errs.InvalidArgument("breakdown", "breakdown requires target=profile and follower_demographics metric")
		}
	}

	var (
		resultMetrics []threads.InsightMetric
		hint          string
	)
	ref, err := s.withThreadsAccount(ctx, args.Account, accounts.ScopeThreadsManageInsights, func(ctx context.Context, api threads.ThreadsAPI, ref domain.AccountRef, tok accounts.Token) error {
		if target == "post" {
			ms, err := api.MediaInsights(ctx, tok.Value, postID, metrics)
			if err != nil {
				return err
			}
			resultMetrics = ms
			return nil
		}

		// Profile insights: only request follower_demographics when followers_count >= 100 (STORY-04-06 AC5).
		if !wantsDemographics {
			ms, err := api.UserInsights(ctx, tok.Value, ref.MetaUserID, threads.UserInsightsOptions{
				Metrics: metrics,
				Since:   since,
				Until:   until,
			})
			if err != nil {
				return err
			}
			resultMetrics = ms
			return nil
		}

		nonDemo := make([]string, 0, len(metrics))
		hasFollowersCount := false
		for _, m := range metrics {
			if m == "follower_demographics" {
				continue
			}
			if m == "followers_count" {
				hasFollowersCount = true
			}
			nonDemo = append(nonDemo, m)
		}
		fetchBase := append([]string(nil), nonDemo...)
		if !hasFollowersCount {
			fetchBase = append(fetchBase, "followers_count")
		}

		baseMetrics, err := api.UserInsights(ctx, tok.Value, ref.MetaUserID, threads.UserInsightsOptions{
			Metrics: fetchBase,
			Since:   since,
			Until:   until,
		})
		if err != nil {
			return err
		}

		followers := 0
		foundFollowers := false
		filtered := make([]threads.InsightMetric, 0, len(baseMetrics)+1)
		for _, m := range baseMetrics {
			if m.Name == "followers_count" {
				if v, ok := m.IntValue(); ok {
					followers = v
					foundFollowers = true
				}
				if !hasFollowersCount {
					continue
				}
			}
			filtered = append(filtered, m)
		}

		if foundFollowers && followers < demographicsMinFollowers {
			hint = "follower_demographics requires at least 100 followers"
			resultMetrics = filtered
			return nil
		}

		demoMetrics, err := api.UserInsights(ctx, tok.Value, ref.MetaUserID, threads.UserInsightsOptions{
			Metrics:   []string{"follower_demographics"},
			Breakdown: breakdown,
			Since:     since,
			Until:     until,
		})
		if err != nil {
			return err
		}
		filtered = append(filtered, demoMetrics...)
		resultMetrics = filtered
		return nil
	})
	if err != nil {
		return nil, err
	}

	if resultMetrics == nil {
		resultMetrics = []threads.InsightMetric{}
	}
	out := threadsGetInsightsOutput{
		Target:  target,
		PostID:  postID,
		Account: ref.Handle,
		Metrics: resultMetrics,
		Hint:    hint,
	}
	return Result{Structured: out}, nil
}

// ---- threads_lookup_profile (FR-210) -------------------------------------------------

type threadsLookupProfileArgs struct {
	Username     string `json:"username"`
	IncludePosts bool   `json:"include_posts"`
	PostsLimit   *int   `json:"posts_limit"`
	Cursor       string `json:"cursor"`
	Account      string `json:"account"`
}

type threadsLookupProfileOutput struct {
	Username          string           `json:"username"`
	IsVerified        bool             `json:"is_verified"`
	ProfilePictureURL string           `json:"profile_picture_url,omitempty"`
	FollowerCount     int              `json:"follower_count,omitempty"`
	LikesCount        int              `json:"likes_count,omitempty"`
	QuotesCount       int              `json:"quotes_count,omitempty"`
	RepliesCount      int              `json:"replies_count,omitempty"`
	RepostsCount      int              `json:"reposts_count,omitempty"`
	ViewsCount        int              `json:"views_count,omitempty"`
	Untrusted         profileUntrusted `json:"untrusted"`
	Posts             []postView       `json:"posts,omitempty"`
	NextCursor        string           `json:"next_cursor,omitempty"`
}

func (s *Server) handleThreadsLookupProfile(ctx context.Context, call Call) (Reply, error) {
	var args threadsLookupProfileArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	username := strings.TrimPrefix(strings.TrimSpace(args.Username), "@")
	if !threadsUsernamePattern.MatchString(username) {
		return nil, errs.InvalidArgument("username", "username must be 1-30 characters matching [A-Za-z0-9._] (leading '@' is stripped)")
	}

	postsLimit := defaultProfilePostsLimit
	if args.PostsLimit != nil {
		if *args.PostsLimit < 1 || *args.PostsLimit > maxProfilePostsLimit {
			return nil, errs.InvalidArgument("posts_limit", fmt.Sprintf("posts_limit must be between 1 and %d", maxProfilePostsLimit))
		}
		postsLimit = *args.PostsLimit
	}

	var (
		profile threads.PublicProfile
		page    threads.PostPage
	)
	if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		p, err := api.ProfileLookup(ctx, tok.Value, username)
		if err != nil {
			return err
		}
		profile = p
		if args.IncludePosts {
			pp, err := api.ProfilePosts(ctx, tok.Value, username, postsLimit, args.Cursor)
			if err != nil {
				return err
			}
			page = pp
		}
		return nil
	}); err != nil {
		return nil, err
	}

	out := threadsLookupProfileOutput{
		Username:          profile.Username,
		IsVerified:        profile.IsVerified,
		ProfilePictureURL: profile.ProfilePictureURL,
		FollowerCount:     profile.FollowerCount,
		LikesCount:        profile.LikesCount,
		QuotesCount:       profile.QuotesCount,
		RepliesCount:      profile.RepliesCount,
		RepostsCount:      profile.RepostsCount,
		ViewsCount:        profile.ViewsCount,
		Untrusted: profileUntrusted{
			Untrusted: true,
			Source:    untrustedSource,
			Notice:    untrustedNotice,
			Name:      profile.Name,
			Biography: profile.Biography,
		},
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Profile @%s (verified=%t, followers=%d)\n", profile.Username, profile.IsVerified, profile.FollowerCount)
	_, _ = fmt.Fprintf(&b, "name: %s\n", wrapUntrustedText(profile.Name))
	_, _ = fmt.Fprintf(&b, "biography: %s", wrapUntrustedText(profile.Biography))

	if args.IncludePosts {
		views := make([]postView, 0, len(page.Posts))
		for _, p := range page.Posts {
			views = append(views, buildPostView(p, nil))
		}
		out.Posts = views
		out.NextCursor = page.NextCursor
		b.WriteByte('\n')
		b.WriteString(formatPostsText(views, page.NextCursor))
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

// ---- threads_search_locations (FR-211) -----------------------------------------------

type threadsSearchLocationsArgs struct {
	Q          string   `json:"q"`
	Latitude   *float64 `json:"latitude"`
	Longitude  *float64 `json:"longitude"`
	LocationID string   `json:"location_id"`
	Account    string   `json:"account"`
}

type locationView struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Address    string   `json:"address,omitempty"`
	City       string   `json:"city,omitempty"`
	Country    string   `json:"country,omitempty"`
	Latitude   *float64 `json:"latitude,omitempty"`
	Longitude  *float64 `json:"longitude,omitempty"`
	PostalCode string   `json:"postal_code,omitempty"`
}

type threadsSearchLocationsOutput struct {
	Locations []locationView `json:"locations"`
	Location  *locationView  `json:"location,omitempty"`
}

func toLocationView(loc threads.Location) locationView {
	return locationView{
		ID:         loc.ID,
		Name:       loc.Name,
		Address:    loc.Address,
		City:       loc.City,
		Country:    loc.Country,
		Latitude:   loc.Latitude,
		Longitude:  loc.Longitude,
		PostalCode: loc.PostalCode,
	}
}

func (s *Server) handleThreadsSearchLocations(ctx context.Context, call Call) (Reply, error) {
	var args threadsSearchLocationsArgs
	if err := decodeArgs(call.Args, &args); err != nil {
		return nil, err
	}

	locID := strings.TrimSpace(args.LocationID)
	q := strings.TrimSpace(args.Q)

	if locID != "" {
		if !isValidMetaID(locID) {
			return nil, errs.InvalidArgument("location_id", "location_id must be a non-empty alphanumeric/underscore ID")
		}
		var loc threads.Location
		if _, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
			l, err := api.GetLocation(ctx, tok.Value, locID)
			if err != nil {
				return err
			}
			loc = l
			return nil
		}); err != nil {
			return nil, err
		}
		v := toLocationView(loc)
		out := threadsSearchLocationsOutput{
			Locations: []locationView{v},
			Location:  &v,
		}
		text := fmt.Sprintf("Location %s: %s", v.ID, wrapUntrustedText(v.Name))
		if v.Address != "" {
			text += fmt.Sprintf(" (%s)", wrapUntrustedText(v.Address))
		}
		return Result{
			Text:       text,
			Structured: out,
		}, nil
	}

	if (args.Latitude != nil) != (args.Longitude != nil) {
		return nil, errs.InvalidArgument("latitude", "latitude and longitude must both be provided together")
	}
	if args.Latitude != nil && (*args.Latitude < -90 || *args.Latitude > 90) {
		return nil, errs.InvalidArgument("latitude", "latitude must be between -90 and 90")
	}
	if args.Longitude != nil && (*args.Longitude < -180 || *args.Longitude > 180) {
		return nil, errs.InvalidArgument("longitude", "longitude must be between -180 and 180")
	}
	if q == "" && args.Latitude == nil {
		return nil, errs.InvalidArgument("q", "q or latitude/longitude (or location_id) is required")
	}

	var locs []threads.Location
	ref, err := s.withThreadsAccount(ctx, args.Account, "", func(ctx context.Context, api threads.ThreadsAPI, _ domain.AccountRef, tok accounts.Token) error {
		ls, err := api.SearchLocations(ctx, tok.Value, q, args.Latitude, args.Longitude)
		if err != nil {
			return err
		}
		locs = ls
		return nil
	})
	if err != nil {
		return nil, err
	}

	if s.opts.Quota != nil {
		if recErr := s.opts.Quota.Record(ctx, ref.ID, domain.BucketLocationSearch); recErr != nil {
			return nil, recErr
		}
	}

	views := make([]locationView, 0, len(locs))
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Locations (%d):", len(locs))
	for _, l := range locs {
		v := toLocationView(l)
		views = append(views, v)
		_, _ = fmt.Fprintf(&b, "\n- id=%s name=%s", v.ID, wrapUntrustedText(v.Name))
		if v.Address != "" {
			_, _ = fmt.Fprintf(&b, " address=%s", wrapUntrustedText(v.Address))
		}
	}
	return Result{
		Text:       b.String(),
		Structured: threadsSearchLocationsOutput{Locations: views},
	}, nil
}
