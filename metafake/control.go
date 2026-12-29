package metafake

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"time"
)

// FaultKind selects a fault behavior.
type FaultKind string

const (
	Status5xx         FaultKind = "status_5xx"
	Timeout           FaultKind = "timeout"
	DropAfterCommit   FaultKind = "drop_after_commit"
	RateLimit         FaultKind = "rate_limit"
	TokenExpired      FaultKind = "token_expired"
	ContainerStuck    FaultKind = "container_stuck"
	ContainerError    FaultKind = "container_error"
	AccountIneligible FaultKind = "account_ineligible"
	GraphError        FaultKind = "graph_error"
)

// Request describes an incoming request passed to Fault.Match and Fault.OnRequest.
type Request struct {
	Endpoint string
	Account  string
	Query    url.Values
	Form     url.Values
	Seq      int // 1-based count of requests to Endpoint
}

// Instagram comment, insights, and messaging fault endpoint names.
const (
	EndpointIGCommentsList         = "ig_comments_list"
	EndpointIGCommentCreate        = "ig_comment_create"
	EndpointIGCommentRepliesCreate = "ig_comment_replies_create"
	EndpointIGCommentHide          = "ig_comment_hide"
	EndpointIGCommentDelete        = "ig_comment_delete"
	EndpointIGRupload              = "ig_rupload"
	EndpointIGInsights             = "ig_insights"
	EndpointIGDMConversations      = "ig_dm_conversations"
	EndpointIGDMThread             = "ig_dm_thread"
	EndpointIGDMSend               = "ig_dm_send"
	EndpointIGMessengerProfile     = "ig_messenger_profile"
	EndpointIGAudioSearch          = "ig_audio_search"
	EndpointIGStoriesList          = "ig_stories_list"
)

// Fault is one injected failure. Endpoint is a logical endpoint key (me, threads_create, threads_publish, ...).
// Times == 0 means every matching call; N means the next N matching calls.
type Fault struct {
	Kind      FaultKind
	Endpoint  string
	Times     int
	Code      int                 // RateLimit: Meta error code (4, 17, 32, 613)
	Subcode   int                 // RateLimit: Meta error subcode
	Message   string              // ContainerError: error_message
	Commit    bool                // Timeout: commit state mutation before timing out
	Match     func(Request) bool  `json:"-"` // optional: nil matches every request to Endpoint
	OnRequest func(Request)       `json:"-"` // optional: runs synchronously before fault evaluation and state mutation
}

// Faults is the fault control surface.
type Faults struct{ c *core }

// Faults returns the fault control surface.
func (f *Fake) Faults() *Faults { return &Faults{f.c} }

// Add queues a fault (FIFO matching).
func (fs *Faults) Add(f Fault) {
	fs.c.mu.Lock()
	defer fs.c.mu.Unlock()
	fs.c.faults = append(fs.c.faults, &faultEntry{f: f, left: max(f.Times, 0)})
}

// Clear removes all faults.
func (fs *Faults) Clear() {
	fs.c.mu.Lock()
	defer fs.c.mu.Unlock()
	fs.c.faults = nil
}

// Clock is the fake's virtual clock. It starts at testkit.T0 outside a synctest bubble.
type Clock struct{ c *core }

// Clock returns the fake's clock.
func (f *Fake) Clock() *Clock { return &Clock{f.c} }

// Advance moves the fake's time forward.
func (cl *Clock) Advance(d time.Duration) {
	cl.c.mu.Lock()
	defer cl.c.mu.Unlock()
	if d > 0 {
		cl.c.offset += d
	}
}

// Now returns the fake's current time.
func (cl *Clock) Now() time.Time {
	cl.c.mu.Lock()
	defer cl.c.mu.Unlock()
	return cl.c.now()
}

// TokenTag returns "sha256:" followed by the first 8 hex characters of SHA-256(token).
// Call records use this tag so tests can match auth without ever storing a raw token.
func TokenTag(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "sha256:" + hex.EncodeToString(sum[:4])
}

// Call is one handled request. It never holds a token value.
type Call struct {
	Endpoint string
	Method   string
	Host     string
	Path     string
	Account  string
	At       time.Time
	// Outcome is "ok", "error:<code>", "fault:<kind>" or "fetch: skipped|redirect|status_<n>|content_type".
	Outcome string
	Query   url.Values
	Header  http.Header
}

// Post is a published post.
type Post struct {
	ID             string
	Account        string
	Permalink      string
	Text           string
	MediaType      string
	ReplyToID      string
	QuotePostID    string
	RepostedPostID string
	ReplyApprovals bool
	CreatedAt      time.Time
}

// Inspector reads what the fake saw and holds.
type Inspector struct{ c *core }

// Inspect returns the inspector.
func (f *Fake) Inspect() *Inspector { return &Inspector{f.c} }

// Calls returns every handled request in order.
func (in *Inspector) Calls() []Call {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	out := make([]Call, len(in.c.calls))
	for i, c := range in.c.calls {
		out[i] = cloneCall(c)
	}
	return out
}

func cloneCall(c Call) Call {
	if c.Query != nil {
		q := make(url.Values, len(c.Query))
		for k, v := range c.Query {
			q[k] = append([]string(nil), v...)
		}
		c.Query = q
	}
	if c.Header != nil {
		c.Header = c.Header.Clone()
	}
	return c
}

// Posts returns the posts published by the account with the given ID.
func (in *Inspector) Posts(acct string) []Post {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.postsOf(acct)
}

// Container is a media container held by the fake. Status is the status at the fake's current time
// (IN_PROGRESS, FINISHED, ERROR, EXPIRED or PUBLISHED).
type Container struct {
	ID           string
	Account      string
	MediaType    string
	Status       string
	ErrorMessage string
	CreatedAt    time.Time
}

// Containers returns the containers created by the account with the given ID, oldest first.
func (in *Inspector) Containers(acct string) []Container {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.containersOf(acct)
}

// IGMedia returns the Instagram media items for the given IG user ID, oldest first.
func (in *Inspector) IGMedia(igUserID string) []IGMedia {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.igMediaOf(igUserID)
}

// IGComment is an Instagram comment or reply held by the fake.
type IGComment struct {
	ID        string
	ParentID  string
	Text      string
	Username  string
	Hidden    bool
	Timestamp time.Time
	LikeCount int
}

// IGComments returns all non-deleted Instagram comments and replies for the given media ID, oldest first.
func (in *Inspector) IGComments(mediaID string) []IGComment {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.igCommentsOf(mediaID)
}

// IGMessage is an Instagram direct message held by the fake.
type IGMessage struct {
	ID             string
	ConversationID string
	From           string
	To             string
	Text           string
	At             time.Time
	Echo           bool
	Tag            string
}

// IGMessages returns Instagram direct messages matching account and/or conversation, oldest first.
func (in *Inspector) IGMessages(account, conversation string) []IGMessage {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.igMessagesOf(account, conversation)
}

// IGMessengerProfile is the persisted Instagram DM messenger profile state held by the fake.
type IGMessengerProfile struct {
	IceBreakers    []map[string]any
	PersistentMenu []map[string]any
}

// IGMessengerProfile returns the persisted messenger_profile state for igUserID.
func (in *Inspector) IGMessengerProfile(igUserID string) IGMessengerProfile {
	in.c.mu.Lock()
	defer in.c.mu.Unlock()
	return in.c.igMessengerProfileOf(igUserID)
}
