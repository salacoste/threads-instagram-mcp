package metafake

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

// Container state machine timings (virtual time).
const (
	containerReadyAfter  = 10 * time.Second
	containerExpireAfter = 24 * time.Hour
	quotaWindow          = 24 * time.Hour
)

// Container statuses.
const (
	statusInProgress = "IN_PROGRESS"
	statusFinished   = "FINISHED"
	statusError      = "ERROR"
	statusExpired    = "EXPIRED"
	statusPublished  = "PUBLISHED"
)

// bubbleEpochEnd separates synctest bubble time from wall time. A synctest bubble starts at
// midnight UTC 2000-01-01; a wall clock is never that early.
var bubbleEpochEnd = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// core is the single state holder behind both modes. Every field is guarded by mu.
type core struct {
	mu sync.Mutex
	fx map[string]*fixture

	// mediaClient returns the client for media fetches (Server mode). Set once by New.
	mediaClient func() *http.Client

	// Time: inside a synctest bubble the fake follows bubble time; outside it is base (T0).
	// offset holds every Clock.Advance.
	bubble bool
	base   time.Time
	offset time.Duration

	accounts     map[string]*account // by account id
	accountOrder []string
	tokens       map[string]*token // by token value
	apps         map[string]*app   // by client_id
	oauthCodes   map[string]*oauthCode

	containers     map[string]*container
	containerOrder []string
	posts          map[string]*post
	postOrder      []string
	reposts        map[repostKey]string
	mentions       map[string][]*post
	deletes        []deletion

	faults      []*faultEntry
	calls       []Call
	endpointSeq map[string]int

	nContainer int
	nPost      int
	nCode      int
	nToken     int

	// Instagram state (guarded by mu).
	igAccounts       map[string]*igAccount // by IGUserID
	igAccountOrder   []string
	igPages          map[string]*IGPageLink // by PageID
	igContainers     map[string]*igContainer
	igContainerOrder []string
	igMedia          map[string]*igMedia
	igMediaOrder     []string
	igComments          map[string]*igComment
	igCommentOrder      []string
	igConversations     map[string]*igConversation
	igConversationOrder []string
	igMessages          map[string]*igMessage
	igMessageOrder      []string
	igSendTimes         map[string][]time.Time
	igMessengerProfiles map[string]*igMessengerProfile
	nIGContainer        int
	nIGMedia            int
	nIGComment          int
	nIGMessage          int
}

type repostKey struct {
	acct   string
	postID string
}

type account struct {
	Account
}

type token struct {
	acct           string
	scopes         []string // nil means inherit account.Scopes
	shortLived     bool
	expired        bool // set by a TokenExpired fault, cleared by refresh
	expiresAt      time.Time
	grantExpiresAt time.Time
	isIG           bool
	igProfile      IGProfile
}

type container struct {
	id             string
	acct           string
	mediaType      string // request form: TEXT, IMAGE, VIDEO, CAROUSEL
	text           string
	replyTo        string
	quote          string
	topicTag       string
	mediaURL       string
	children       []string
	isItem         bool
	replyApprovals bool
	pollAttachment string
	gifAttachment  string
	isGhostPost    bool
	isSpoilerMedia bool
	textEntities   string
	textAttachment string
	isMadeWithAI   bool
	locationID     string
	replyControl   string
	altText        string
	linkAttachment string
	createdAt      time.Time
	stuck          bool
	errMessage     string
	postID         string
}

type post struct {
	id             string
	acct           string
	authorHandle   string
	shortcode      string
	permalink      string
	text           string
	mediaType      string // Meta form: TEXT_POST, IMAGE, VIDEO, CAROUSEL_ALBUM, REPOST_FACADE
	replyTo        string
	quote          string
	repostedPostID string
	topicTag       string
	replyApprovals bool
	approvalStatus string // "", "pending", "ignored"
	pollAttachment string
	gifAttachment  string
	isGhostPost    bool
	isSpoilerMedia bool
	textEntities   string
	textAttachment string
	isMadeWithAI   bool
	locationID     string
	replyControl   string
	altText        string
	linkAttachment string
	createdAt      time.Time
	hidden         bool
	deleted        bool
}

type deletion struct {
	acct string
	at   time.Time
}

type faultEntry struct {
	f    Fault
	left int // 0: every matching call
}

func newCore(fx map[string]*fixture) *core {
	return &core{
		fx:          fx,
		bubble:      time.Now().Before(bubbleEpochEnd),
		base:        testkit.T0,
		accounts:    map[string]*account{},
		tokens:      map[string]*token{},
		apps:        map[string]*app{},
		oauthCodes:  map[string]*oauthCode{},
		containers:  map[string]*container{},
		posts:       map[string]*post{},
		reposts:     map[repostKey]string{},
		mentions:     map[string][]*post{},
		endpointSeq:  map[string]int{},
		igAccounts:      map[string]*igAccount{},
		igPages:         map[string]*IGPageLink{},
		igContainers:    map[string]*igContainer{},
		igMedia:         map[string]*igMedia{},
		igComments:      map[string]*igComment{},
		igConversations:     map[string]*igConversation{},
		igMessages:          map[string]*igMessage{},
		igSendTimes:         map[string][]time.Time{},
		igMessengerProfiles: map[string]*igMessengerProfile{},
	}
}

// now is the fake's current time. Callers hold mu.
func (c *core) now() time.Time {
	if c.bubble {
		return time.Now().Add(c.offset)
	}
	return c.base.Add(c.offset)
}

// tokenLifetime is expires_in of the refresh fixture.
func (c *core) tokenLifetime() time.Duration {
	if n, ok := c.fx["refresh_access_token"].body["expires_in"].(interface{ Int64() (int64, error) }); ok {
		if v, err := n.Int64(); err == nil {
			return time.Duration(v) * time.Second
		}
	}
	return 60 * 24 * time.Hour
}

func (c *core) addAccount(a Account) {
	a.Scopes = append([]string(nil), a.Scopes...)
	if _, ok := c.accounts[a.ID]; !ok {
		c.accountOrder = append(c.accountOrder, a.ID)
	}
	c.accounts[a.ID] = &account{Account: a}
	if a.Token != "" {
		c.tokens[a.Token] = &token{
			acct:           a.ID,
			expiresAt:      c.now().Add(c.tokenLifetime()),
			grantExpiresAt: c.now().Add(90 * 24 * time.Hour),
		}
	}
}

// status is the container status at time now.
func (ct *container) status(now time.Time) string {
	age := now.Sub(ct.createdAt)
	switch {
	case ct.postID != "":
		return statusPublished
	case ct.errMessage != "":
		return statusError
	case age >= containerExpireAfter:
		return statusExpired
	case ct.stuck:
		return statusInProgress
	case age >= containerReadyAfter:
		return statusFinished
	default:
		return statusInProgress
	}
}

// takeFault returns the first queued fault matching endpoint and req (FIFO) and spends one use of it.
func (c *core) takeFault(endpoint string, req Request) *Fault {
	for i, e := range c.faults {
		if e.f.Endpoint != "" && e.f.Endpoint != endpoint {
			continue
		}
		if e.f.Match != nil && !e.f.Match(req) {
			continue
		}
		f := e.f
		if e.left > 0 {
			e.left--
			if e.left == 0 {
				c.faults = append(c.faults[:i:i], c.faults[i+1:]...)
			}
		}
		return &f
	}
	return nil
}

// action tells the transport what to do after the core answered.
type action int

const (
	actRespond action = iota
	actTimeout        // block until the request context is done
	actDrop           // state committed, then the connection is lost
)

type response struct {
	status int
	body   []byte
	act    action
}

// exchange is one request being handled. It holds the state lock.
type exchange struct {
	c          *core
	ctx        context.Context
	method     string
	host       string
	parts      []string
	query      url.Values
	form       url.Values
	params     url.Values
	jsonBody   map[string]any
	acct       *account
	igAcct     *igAccount
	tok        *token
	tokenValue string
	now        time.Time
	server     bool
	fault      *Fault
	outcome    string
}

func cloneValues(v url.Values) url.Values {
	out := make(url.Values, len(v))
	for k, vals := range v {
		cp := make([]string, len(vals))
		copy(cp, vals)
		out[k] = cp
	}
	return out
}

// readParams reads the query and a form-encoded or JSON body, returning query, form, merged params,
// and an optional decoded JSON object. It reads and closes the body.
func readParams(r *http.Request) (query, form, merged url.Values, jsonBody map[string]any, err error) {
	query = cloneValues(r.URL.Query())
	form = url.Values{}
	merged = cloneValues(query)
	if r.Body == nil || r.Body == http.NoBody {
		return query, form, merged, nil, nil
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if ct := r.Header.Get("Content-Type"); len(b) > 0 {
		switch {
		case strings.HasPrefix(ct, "application/x-www-form-urlencoded"):
			parsed, err := url.ParseQuery(string(b))
			if err != nil {
				return nil, nil, nil, nil, err
			}
			form = parsed
			for k, v := range form {
				merged[k] = append(merged[k], v...)
			}
		case strings.HasPrefix(ct, "application/json"):
			obj, err := decodeObject(b)
			if err != nil {
				return nil, nil, nil, nil, err
			}
			jsonBody = obj
			for k, val := range obj {
				var s string
				switch x := val.(type) {
				case string:
					s = x
				case json.Number:
					s = x.String()
				case bool:
					s = strconv.FormatBool(x)
				default:
					continue
				}
				form.Add(k, s)
				merged.Add(k, s)
			}
		}
	}
	return query, form, merged, jsonBody, nil
}

func tokenOf(r *http.Request, params url.Values) string {
	if h := r.Header.Get("Authorization"); h != "" {
		if v, ok := strings.CutPrefix(h, "Bearer "); ok {
			return strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(h, "OAuth "); ok {
			return strings.TrimSpace(v)
		}
	}
	return params.Get("access_token")
}

// pathParts strips an optional /vX.Y version prefix and splits the path.
func pathParts(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	if v := parts[0]; len(v) > 1 && v[0] == 'v' && strings.Trim(v[1:], "0123456789.") == "" {
		parts = parts[1:]
	}
	return parts
}

// redactedQuery clones q and replaces any sensitive token/secret values with TokenTag.
func redactedQuery(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for k, vals := range q {
		cp := make([]string, len(vals))
		switch k {
		case "access_token", "client_secret", "input_token":
			for i, v := range vals {
				cp[i] = TokenTag(v)
			}
		default:
			copy(cp, vals)
		}
		out[k] = cp
	}
	return out
}

// redactedHeader clones h and replaces Authorization token values with their tagged form.
func redactedHeader(h http.Header) http.Header {
	out := h.Clone()
	if out == nil {
		out = http.Header{}
	}
	if vals := out.Values("Authorization"); len(vals) > 0 {
		redacted := make([]string, len(vals))
		for i, v := range vals {
			switch {
			case strings.HasPrefix(v, "Bearer "):
				tok := strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
				redacted[i] = "Bearer " + TokenTag(tok)
			case strings.HasPrefix(v, "OAuth "):
				tok := strings.TrimSpace(strings.TrimPrefix(v, "OAuth "))
				redacted[i] = "OAuth " + TokenTag(tok)
			case v != "":
				redacted[i] = TokenTag(strings.TrimSpace(v))
			}
		}
		out["Authorization"] = redacted
	}
	return out
}

// serve handles one Graph request for either mode. server reports Server mode (media is fetched).
func (c *core) serve(r *http.Request, server bool) response {
	query, form, params, jsonBody, perr := readParams(r)
	c.mu.Lock()
	defer c.mu.Unlock()
	host := requestHost(r)
	x := &exchange{c: c, ctx: r.Context(), method: r.Method, host: host, parts: pathParts(r.URL.Path),
		query: query, form: form, params: params, jsonBody: jsonBody, now: c.now(), server: server}
	tokVal := tokenOf(r, params)
	var endpoint string
	var resp response
	if c.isIGRequest(host, x.parts, r.Method, tokVal, x.query) {
		endpoint = c.routeIG(x)
		resp = c.dispatchIG(x, endpoint, tokVal, perr)
	} else {
		endpoint = c.route(x)
		resp = c.dispatch(x, endpoint, tokVal, perr)
	}
	call := Call{
		Endpoint: endpoint,
		Method:   r.Method,
		Host:     host,
		Path:     r.URL.Path,
		At:       x.now,
		Query:    redactedQuery(r.URL.Query()),
		Header:   redactedHeader(r.Header),
	}
	if x.igAcct != nil {
		call.Account = x.igAcct.IGUserID
	} else if x.acct != nil {
		call.Account = x.acct.ID
	}
	call.Outcome = x.outcome
	c.calls = append(c.calls, call)
	return resp
}

func (c *core) dispatch(x *exchange, endpoint, tokenValue string, perr error) response {
	if perr != nil {
		return x.fail("error_invalid_param")
	}
	if endpoint != "oauth_access_token" {
		tok := c.tokens[tokenValue]
		if tok == nil && endpoint == "debug_token" && x.params.Get("input_token") != "" {
			tok = c.tokens[x.params.Get("input_token")]
		}
		if tok == nil {
			return x.fail("error_token_expired")
		}
		x.tok, x.tokenValue = tok, tokenValue
		x.acct = c.accounts[tok.acct]
		if endpoint != "refresh_access_token" && endpoint != "debug_token" && (tok.expired || !x.now.Before(tok.expiresAt)) {
			return x.fail("error_token_expired")
		}
	}
	h := handlers[endpoint]
	if h == nil {
		return x.fail("error_invalid_param")
	}
	c.endpointSeq[endpoint]++
	acctID := ""
	if x.acct != nil {
		acctID = x.acct.ID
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
			// Run OnRequest synchronously without holding mu so callbacks can call Inspect() or query DBs safely.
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
			r := x.fail("error_private_profile")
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
		default: // ContainerStuck, ContainerError: the handler reads x.fault.
			r := h(x)
			if x.outcome == "ok" || strings.HasPrefix(x.outcome, "fetch: skipped") {
				x.outcome = kind
			}
			return r
		}
	}
	return h(x)
}

// route maps a request to a logical endpoint key. Callers hold mu.
func (c *core) route(x *exchange) string {
	p, m := x.parts, x.method
	switch len(p) {
	case 1:
		switch {
		case p[0] == "me" && m == http.MethodGet:
			return "me"
		case p[0] == "refresh_access_token" && m == http.MethodGet:
			return "refresh_access_token"
		case p[0] == "access_token" && m == http.MethodGet:
			return "exchange_long_lived"
		case p[0] == "debug_token" && m == http.MethodGet:
			return "debug_token"
		case p[0] == "keyword_search" && m == http.MethodGet:
			return "keyword_search"
		case p[0] == "oembed" && m == http.MethodGet:
			return EndpointThreadsOEmbed
		case m == http.MethodDelete:
			return "delete"
		case m == http.MethodGet:
			if c.containers[p[0]] != nil {
				return "container_status"
			}
			if c.accounts[p[0]] != nil {
				return "me"
			}
			return "thread_get"
		}
	case 2:
		switch {
		case p[0] == "oauth" && p[1] == "access_token" && m == http.MethodPost:
			return "oauth_access_token"
		case p[1] == "threads" && m == http.MethodPost:
			return "threads_create"
		case p[1] == "threads" && m == http.MethodGet:
			return "threads_list"
		case p[1] == "threads_publish" && m == http.MethodPost:
			return "threads_publish"
		case p[1] == "threads_publishing_limit" && m == http.MethodGet:
			return "publishing_limit"
		case p[1] == "mentions" && m == http.MethodGet:
			return "mentions"
		case p[1] == "threads_insights" && m == http.MethodGet:
			return "insights_user"
		case p[1] == "insights" && m == http.MethodGet:
			return "insights_media"
		case p[1] == "replies" && m == http.MethodGet:
			return "replies"
		case p[1] == "conversation" && m == http.MethodGet:
			return "conversation"
		case p[1] == "manage_reply" && m == http.MethodPost:
			return "manage_reply"
		case p[1] == "repost" && m == http.MethodPost:
			return "repost"
		case p[1] == "pending_replies" && m == http.MethodGet:
			return "pending_replies"
		case p[1] == "manage_pending_reply" && m == http.MethodPost:
			return "manage_pending_reply"
		}
	}
	return "unknown"
}

// render returns status and body and records an ok outcome unless one is set.
func (x *exchange) render(status int, body map[string]any) response {
	if x.outcome == "" {
		x.outcome = "ok"
	}
	return response{status: status, body: encodeJSON(body)}
}

// ok renders a 200 body.
func (x *exchange) ok(body map[string]any) response { return x.render(http.StatusOK, body) }

// tmpl returns a copy of a fixture body.
func (x *exchange) tmpl(name string) map[string]any { return cloneMap(x.c.fx[name].body) }

// fail renders an error fixture and records error:<code>.
func (x *exchange) fail(name string) response {
	f := x.c.fx[name]
	body := cloneMap(f.body)
	x.outcome = "error:" + fmt.Sprint(obj(body, "error")["code"])
	return response{status: f.status, body: encodeJSON(body)}
}

// rateLimited renders error_rate_limit_<code> with the given subcode (absent when 0).
func (x *exchange) rateLimited(code, subcode int) response {
	f := x.c.fx["error_rate_limit_"+strconv.Itoa(code)]
	if f == nil {
		f = x.c.fx["error_rate_limit_4"]
	}
	body := cloneMap(f.body)
	e := obj(body, "error")
	set(e, "code", code)
	if subcode == 0 {
		delete(e, "error_subcode")
	} else {
		e["error_subcode"] = subcode
	}
	x.outcome = "error:" + strconv.Itoa(code)
	return response{status: http.StatusBadRequest, body: encodeJSON(body)}
}

// user resolves the {user} path segment: "me" or the token's own account id.
func (x *exchange) user() (*account, bool) {
	if x.acct == nil {
		return nil, false
	}
	if seg := x.parts[0]; seg == "me" || seg == x.acct.ID {
		return x.acct, true
	}
	return nil, false
}

// --- Inspector projections (callers hold mu) ---

func (p *post) public() Post {
	return Post{
		ID:             p.id,
		Account:        p.acct,
		Permalink:      p.permalink,
		Text:           p.text,
		MediaType:      p.mediaType,
		ReplyToID:      p.replyTo,
		QuotePostID:    p.quote,
		RepostedPostID: p.repostedPostID,
		ReplyApprovals: p.replyApprovals,
		CreatedAt:      p.createdAt,
	}
}

func (c *core) postsOf(acct string) []Post {
	out := []Post{}
	for _, id := range c.postOrder {
		if p := c.posts[id]; p.acct == acct && !p.deleted {
			out = append(out, p.public())
		}
	}
	return out
}

func (c *core) containersOf(acct string) []Container {
	now := c.now()
	out := []Container{}
	for _, id := range c.containerOrder {
		ct := c.containers[id]
		if ct.acct != acct {
			continue
		}
		out = append(out, Container{ID: ct.id, Account: ct.acct, MediaType: ct.mediaType,
			Status: ct.status(now), ErrorMessage: ct.errMessage, CreatedAt: ct.createdAt})
	}
	return out
}
