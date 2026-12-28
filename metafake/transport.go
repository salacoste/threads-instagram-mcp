package metafake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// roundTripper is the in-memory mode. It opens no sockets and starts no goroutines, so it is
// safe inside a synctest bubble.
type roundTripper struct{ c *core }

func (rt roundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := rt.c.serve(req, false)
	switch resp.act {
	case actTimeout:
		<-req.Context().Done()
		return nil, req.Context().Err()
	case actDrop:
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{
		Status:        strconv.Itoa(resp.status) + " " + http.StatusText(resp.status),
		StatusCode:    resp.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        http.Header{"Content-Type": {"application/json; charset=UTF-8"}},
		Body:          io.NopCloser(bytes.NewReader(resp.body)),
		ContentLength: int64(len(resp.body)),
		Request:       req,
	}, nil
}

// handler is the Server mode: the same core behind net/http, plus the /__control endpoints
// and a lightweight HTML OAuth consent dialog (/dialog/oauth, /oauth/authorize) for L5 browser tests.
func (f *Fake) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/__control/"); ok {
			f.control(w, r, rest)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/dialog/oauth") || strings.HasSuffix(r.URL.Path, "/oauth/authorize") {
			f.handleOAuthDialog(w, r)
			return
		}
		resp := f.c.serve(r, true)
		switch resp.act {
		case actTimeout:
			<-r.Context().Done()
			return
		case actDrop:
			panic(http.ErrAbortHandler) // the post is committed; the client loses the connection
		}
		w.Header().Set("Content-Type", "application/json; charset=UTF-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(resp.body)))
		w.WriteHeader(resp.status)
		_, _ = w.Write(resp.body)
	})
}

func (f *Fake) handleOAuthDialog(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
		state := strings.TrimSpace(r.FormValue("state"))
		if redirectURI == "" {
			http.Error(w, "missing redirect_uri", http.StatusBadRequest)
			return
		}
		f.c.mu.Lock()
		f.c.nCode++
		code := fmt.Sprintf("mf_ig_code_%04d", f.c.nCode)
		f.c.mu.Unlock()

		sep := "?"
		if strings.Contains(redirectURI, "?") {
			sep = "&"
		}
		http.Redirect(w, r, fmt.Sprintf("%s%scode=%s&state=%s", redirectURI, sep, code, state), http.StatusFound)
		return
	}

	q := r.URL.Query()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w,
		`<!doctype html><html><body><h1>Meta OAuth Consent</h1><form id="oauth-consent" method="POST" action="%s">`+
			`<input type="hidden" name="client_id" value="%s">`+
			`<input type="hidden" name="redirect_uri" value="%s">`+
			`<input type="hidden" name="state" value="%s">`+
			`<input type="hidden" name="scope" value="%s">`+
			`<button type="submit" name="approve" value="1">Continue</button></form></body></html>`,
		r.URL.Path,
		q.Get("client_id"),
		q.Get("redirect_uri"),
		q.Get("state"),
		q.Get("scope"),
	)
}

// control serves /__control/{faults,clock,inspect,emit_webhook,seed}. It mirrors the Go control
// methods, and its requests are not logged as Calls.
func (f *Fake) control(w http.ResponseWriter, r *http.Request, what string) {
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(encodeJSON(v))
	}
	bad := func(err error) { reply(http.StatusBadRequest, map[string]string{"error": err.Error()}) }
	decode := func(v any) error {
		defer r.Body.Close()
		return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
	}

	switch {
	case what == "faults" && r.Method == http.MethodPost:
		var fault Fault
		if err := decode(&fault); err != nil {
			bad(err)
			return
		}
		f.Faults().Add(fault)
		reply(http.StatusOK, map[string]bool{"ok": true})
	case what == "faults" && r.Method == http.MethodDelete:
		f.Faults().Clear()
		reply(http.StatusOK, map[string]bool{"ok": true})
	case what == "clock" && r.Method == http.MethodPost:
		var body struct {
			Advance string `json:"advance"`
		}
		if err := decode(&body); err != nil {
			bad(err)
			return
		}
		d, err := time.ParseDuration(body.Advance)
		if err != nil || d < 0 {
			bad(fmt.Errorf("advance must be a non-negative duration: %q", body.Advance))
			return
		}
		f.Clock().Advance(d)
		reply(http.StatusOK, map[string]time.Time{"now": f.Clock().Now()})
	case what == "inspect" && r.Method == http.MethodGet:
		reply(http.StatusOK, f.snapshot())
	case what == "emit_webhook" && r.Method == http.MethodPost:
		var body struct {
			URL     string          `json:"url"`
			Field   string          `json:"field"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := decode(&body); err != nil {
			bad(err)
			return
		}
		resp, err := f.EmitWebhook(body.URL, body.Field, body.Payload)
		if err != nil {
			bad(err)
			return
		}
		resp.Body.Close()
		reply(http.StatusOK, map[string]int{"status": resp.StatusCode})
	case what == "emit_ig_message" && r.Method == http.MethodPost:
		var body struct {
			URL   string          `json:"url"`
			From  string          `json:"from"`
			To    string          `json:"to"`
			Text  string          `json:"text"`
			MID   string          `json:"mid"`
			At    string          `json:"at"`
			Echo  bool            `json:"echo"`
			Event json.RawMessage `json:"event"`
		}
		if err := decode(&body); err != nil {
			bad(err)
			return
		}
		ev := IGMessageEvent{
			From: body.From,
			To:   body.To,
			Text: body.Text,
			MID:  body.MID,
			Echo: body.Echo,
		}
		atStr := body.At
		if len(body.Event) > 0 {
			var nested struct {
				From string `json:"from"`
				To   string `json:"to"`
				Text string `json:"text"`
				MID  string `json:"mid"`
				At   string `json:"at"`
				Echo bool   `json:"echo"`
			}
			if err := json.Unmarshal(body.Event, &nested); err != nil {
				bad(err)
				return
			}
			ev = IGMessageEvent{
				From: nested.From,
				To:   nested.To,
				Text: nested.Text,
				MID:  nested.MID,
				Echo: nested.Echo,
			}
			atStr = nested.At
		}
		if atStr != "" {
			parsedAt, err := time.Parse(time.RFC3339, atStr)
			if err != nil {
				bad(fmt.Errorf("invalid at timestamp %q: %w", atStr, err))
				return
			}
			ev.At = parsedAt
		}
		if err := f.EmitIGMessage(body.URL, ev); err != nil {
			bad(err)
			return
		}
		reply(http.StatusOK, map[string]bool{"ok": true})
	case what == "delete_ig_comment" && r.Method == http.MethodPost:
		var body struct {
			CommentID string `json:"comment_id"`
		}
		if err := decode(&body); err != nil {
			bad(err)
			return
		}
		if body.CommentID == "" {
			bad(fmt.Errorf("comment_id is required"))
			return
		}
		f.DeleteIGComment(body.CommentID)
		reply(http.StatusOK, map[string]bool{"ok": true})
	case what == "seed" && r.Method == http.MethodPost:
		var body struct {
			Name string `json:"name"`
		}
		if err := decode(&body); err != nil {
			bad(err)
			return
		}
		if !knownSeeds[body.Name] {
			bad(fmt.Errorf("unknown seed %q", body.Name))
			return
		}
		f.Seed(body.Name)
		reply(http.StatusOK, map[string]bool{"ok": true})
	default:
		reply(http.StatusNotFound, map[string]string{"error": "unknown control endpoint " + r.Method + " /__control/" + what})
	}
}

var knownSeeds = map[string]bool{
	"one-account": true, "two-accounts": true, "two-accounts-default": true, "account-no-keyword-search": true,
	"account-99-followers": true, "account-private": true, "posts-250": true,
	"account-injection-bio": true, "post-with-thread": true, "account-no-mentions-scope": true,
	"account-no-insights-scope": true,
	"account-no-location-scope": true, "post-with-pending-replies": true, "account-no-manage-replies": true,
	"ig-unified-one": true, "ig-fb-page-one": true, "ig-login-one": true, "ig-personal": true,
	"ig-limit-50": true, "ig-limit-100": true, "ig-media-30": true, "ig-no-publish-scope": true,
	"ig-business-with-comments": true, "ig-business-no-comment-scope": true, "ig-business-no-insights-scope": true,
	"ig-dm-user-wrote-1h-ago": true, "ig-dm-user-wrote-25h-ago": true, "ig-dm-user-wrote-6d-ago": true,
	"ig-dm-no-user-message": true, "ig-dm-access-disabled": true, "ig-dm-three-threads": true,
}

// snapshot is the body of GET /__control/inspect.
func (f *Fake) snapshot() any {
	c := f.c
	c.mu.Lock()
	defer c.mu.Unlock()
	posts := map[string][]Post{}
	containers := map[string][]Container{}
	for _, id := range c.accountOrder {
		posts[id] = c.postsOf(id)
		containers[id] = c.containersOf(id)
	}
	igMedia := map[string][]IGMedia{}
	igMessages := map[string][]IGMessage{}
	for _, id := range c.igAccountOrder {
		igMedia[id] = c.igMediaOf(id)
		igMessages[id] = c.igMessagesOf(id, "")
	}
	igComments := map[string][]IGComment{}
	for _, id := range c.igMediaOrder {
		igComments[id] = c.igCommentsOf(id)
	}
	return map[string]any{
		"calls":       append([]Call{}, c.calls...),
		"posts":       posts,
		"containers":  containers,
		"ig_media":    igMedia,
		"ig_comments": igComments,
		"ig_messages": igMessages,
	}
}
