package publish_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/threads"
	"github.com/salacoste/threads-instagram-mcp/internal/publish"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func publishContainerReq(text string) threads.CreateContainerRequest {
	return threads.CreateContainerRequest{
		MediaType: "TEXT",
		Text:      text,
	}
}

// T-07-06-1
// FR-044 AC1
func TestFlow_ReplyQuoteRepost_HappyPath(t *testing.T) {
	t.Run("reply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			_, approval := prepareAndApprove(t, e, domain.ReplyIntent{
				ReplyTo: "P1",
				Text:    "thanks for posting",
			})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.PUBLISHED {
				t.Fatalf("Execute reply: phase=%s err=%v", op.Phase, err)
			}
			repUsage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketReplies)
			postUsage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
			if repUsage.Used != 1 || postUsage.Used != 0 {
				t.Errorf("usage replies=%d posts=%d, want 1 and 0", repUsage.Used, postUsage.Used)
			}
			var found bool
			for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
				if p.ID == op.MediaID && p.ReplyToID == "P1" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected reply %q with reply_to_id=P1 in metafake", op.MediaID)
			}
		})
	})

	t.Run("quote", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			_, approval := prepareAndApprove(t, e, domain.PostIntent{
				QuotePostID: "P1",
				Text:        "see this post",
			})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.PUBLISHED {
				t.Fatalf("Execute quote: phase=%s err=%v", op.Phase, err)
			}
			postUsage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
			if postUsage.Used != 1 {
				t.Errorf("posts usage = %d, want 1", postUsage.Used)
			}
			var found bool
			for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
				if p.ID == op.MediaID && p.QuotePostID == "P1" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected quote post %q with quote_post_id=P1", op.MediaID)
			}
		})
	})

	t.Run("repost", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			_, approval := prepareAndApprove(t, e, domain.RepostIntent{PostID: "P1"})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.PUBLISHED {
				t.Fatalf("Execute repost: phase=%s err=%v", op.Phase, err)
			}
			if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 0 {
				t.Errorf("repost created %d containers, want 0 (direct-action)", n)
			}
			postUsage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
			if postUsage.Used != 1 {
				t.Errorf("posts usage = %d, want 1 (OQ-09)", postUsage.Used)
			}
			var found bool
			for _, p := range e.mf.Inspect().Posts(metafake.OneAccountID) {
				if p.ID == op.MediaID && p.RepostedPostID == "P1" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected repost %q of P1 in metafake", op.MediaID)
			}
		})
	})
}

// T-07-06-5
// FR-044 AC2
func TestFlow_ReplyAndRepostReconcile_DropAfterCommit(t *testing.T) {
	t.Run("reply", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			initialPosts := len(e.mf.Inspect().Posts(metafake.OneAccountID))
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "threads_publish",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.ReplyIntent{
				ReplyTo: "P1",
				Text:    "dropped reply",
			})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute reply: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne reply: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if got := len(e.mf.Inspect().Posts(metafake.OneAccountID)); got != initialPosts+1 {
				t.Errorf("posts count = %d, want %d (exactly 1 new reply)", got, initialPosts+1)
			}
		})
	})

	t.Run("repost", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newTestEnv(t, envOpts{seed: "post-with-thread"})
			initialPosts := len(e.mf.Inspect().Posts(metafake.OneAccountID))
			e.mf.Faults().Add(metafake.Fault{
				Kind:     metafake.DropAfterCommit,
				Endpoint: "repost",
				Times:    1,
			})

			_, approval := prepareAndApprove(t, e, domain.RepostIntent{PostID: "P1"})
			op, err := e.exec.Execute(context.Background(), approval)
			if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
				t.Fatalf("Execute repost: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
			}

			reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
			if err != nil || reconciled.Phase != domain.PUBLISHED {
				t.Fatalf("ReconcileOne repost: phase=%s err=%v, want PUBLISHED", reconciled.Phase, err)
			}
			if got := len(e.mf.Inspect().Posts(metafake.OneAccountID)); got != initialPosts+1 {
				t.Errorf("posts count = %d, want %d (exactly 1 new repost)", got, initialPosts+1)
			}
			postUsage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
			if postUsage.Used != 1 {
				t.Errorf("posts usage after repost reconcile = %d, want 1", postUsage.Used)
			}
		})
	})
}

// T-07-07-2
// FR-045 AC2
func TestFlow_ChainSequential_None(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		_, approval := prepareAndApprove(t, e, domain.ChainIntent{
			Links: []domain.PostIntent{
				{Text: "link 1"},
				{Text: "link 2"},
				{Text: "link 3"},
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil {
			t.Fatalf("Execute chain: %v", err)
		}
		if op.Phase != domain.PUBLISHED {
			t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
		}

		links, err := publish.ParseChainLinks(op)
		if err != nil || len(links) != 3 {
			t.Fatalf("ParseChainLinks: links=%+v err=%v", links, err)
		}
		for i, l := range links {
			if l.Phase != domain.PUBLISHED || l.MediaID == "" || l.Permalink == "" {
				t.Errorf("link[%d] = %+v, want PUBLISHED with media_id & permalink", i, l)
			}
		}

		// Verify strict sequential order: create(1) .. publish(1) .. create(2) .. publish(2) .. create(3) .. publish(3).
		var seq []string
		for _, c := range e.mf.Inspect().Calls() {
			if c.Endpoint == "threads_create" || c.Endpoint == "threads_publish" {
				seq = append(seq, c.Endpoint)
			}
		}
		wantSeq := []string{
			"threads_create", "threads_publish",
			"threads_create", "threads_publish",
			"threads_create", "threads_publish",
		}
		if strings.Join(seq, ",") != strings.Join(wantSeq, ",") {
			t.Fatalf("create/publish order = %v, want %v", seq, wantSeq)
		}

		posts := e.mf.Inspect().Posts(metafake.OneAccountID)
		if len(posts) != 3 {
			t.Fatalf("posts count = %d, want 3", len(posts))
		}
		if posts[0].ReplyToID != "" {
			t.Errorf("link 1 reply_to_id = %q, want empty", posts[0].ReplyToID)
		}
		if posts[1].ReplyToID != posts[0].ID {
			t.Errorf("link 2 reply_to_id = %q, want %q", posts[1].ReplyToID, posts[0].ID)
		}
		if posts[2].ReplyToID != posts[1].ID {
			t.Errorf("link 3 reply_to_id = %q, want %q", posts[2].ReplyToID, posts[1].ID)
		}

		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 3 {
			t.Errorf("posts usage = %d, want 3", usage.Used)
		}
	})
}

// T-07-07-3
// FR-045 AC3
func TestFlow_ChainFailsAtLink2_ContainerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.ContainerError,
			Endpoint: "threads_create",
			Times:    1,
			Message:  "link 2 media failed",
			Match: func(req metafake.Request) bool {
				return req.Seq == 2
			},
		})

		_, approval := prepareAndApprove(t, e, domain.ChainIntent{
			Links: []domain.PostIntent{
				{Text: "link 1 ok"},
				{Text: "link 2 fails"},
				{Text: "link 3 never starts"},
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err == nil {
			t.Fatalf("expected error on link 2 failure, got nil")
		}
		if op.Phase != domain.FAILED {
			t.Fatalf("op phase = %s, want FAILED", op.Phase)
		}

		links, decErr := publish.ParseChainLinks(op)
		if decErr != nil || len(links) != 3 {
			t.Fatalf("ParseChainLinks: %+v err=%v", links, decErr)
		}
		if links[0].Phase != domain.PUBLISHED || links[0].MediaID == "" {
			t.Errorf("link 0 = %+v, want PUBLISHED", links[0])
		}
		if links[1].Phase != domain.FAILED || links[1].Error == nil || links[1].Error.Upstream == nil {
			t.Fatalf("link 1 = %+v, want FAILED with upstream error", links[1])
		}
		if !strings.HasPrefix(links[1].Error.Upstream.Message, "[untrusted] ") {
			t.Errorf("link 1 upstream message = %q, want [untrusted] prefix", links[1].Error.Upstream.Message)
		}
		if links[2].Phase != domain.PREPARED || links[2].ContainerID != "" {
			t.Errorf("link 2 = %+v, want PREPARED (not started)", links[2])
		}

		if n := countCalls(e.mf.Inspect().Calls(), "threads_create"); n != 2 {
			t.Errorf("threads_create calls = %d, want 2 (no create for link 3)", n)
		}
		if posts := e.mf.Inspect().Posts(metafake.OneAccountID); len(posts) != 1 {
			t.Errorf("posts count = %d, want 1", len(posts))
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 1 {
			t.Errorf("posts usage = %d, want 1 (2 released)", usage.Used)
		}
	})
}

// T-07-07-4
// FR-045 AC4
func TestFlow_ChainReconcileLink2_DropAfterCommit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.DropAfterCommit,
			Endpoint: "threads_publish",
			Times:    1,
			Match: func(req metafake.Request) bool {
				return req.Seq == 2
			},
		})

		_, approval := prepareAndApprove(t, e, domain.ChainIntent{
			Links: []domain.PostIntent{
				{Text: "chain link 1"},
				{Text: "chain link 2 dropped"},
				{Text: "chain link 3 after reconcile"},
			},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("Execute chain: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
		}

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne chain: %v", err)
		}
		if reconciled.Phase != domain.PUBLISHED {
			t.Fatalf("reconciled phase = %s, want PUBLISHED", reconciled.Phase)
		}

		links, err := publish.ParseChainLinks(reconciled)
		if err != nil || len(links) != 3 {
			t.Fatalf("ParseChainLinks: %+v err=%v", links, err)
		}
		for i, l := range links {
			if l.Phase != domain.PUBLISHED || l.MediaID == "" {
				t.Errorf("link[%d] = %+v, want PUBLISHED", i, l)
			}
		}

		posts := e.mf.Inspect().Posts(metafake.OneAccountID)
		if len(posts) != 3 {
			t.Fatalf("inspect.Posts = %d, want exactly 3", len(posts))
		}
		if posts[2].ReplyToID != posts[1].ID {
			t.Errorf("link 3 reply_to_id = %q, want link 2 ID %q", posts[2].ReplyToID, posts[1].ID)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 3 {
			t.Errorf("posts usage = %d, want 3", usage.Used)
		}
	})
}

// T-07-07-5
// FR-045 AC4
func TestFlow_ChainReconcileLink2_ContainerExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		e.mf.Faults().Add(metafake.Fault{
			Kind:     metafake.Timeout,
			Endpoint: "threads_publish",
			Times:    1,
			Match: func(req metafake.Request) bool {
				return req.Seq == 2
			},
		})

		_, approval := prepareAndApprove(t, e, domain.ChainIntent{
			Links: []domain.PostIntent{
				{Text: "chain link 1"},
				{Text: "chain link 2 expires"},
				{Text: "chain link 3 not published"},
			},
		})

		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		op, err := e.exec.Execute(ctx, approval)
		if err != nil || op.Phase != domain.OUTCOME_UNKNOWN {
			t.Fatalf("Execute chain: phase=%s err=%v, want OUTCOME_UNKNOWN", op.Phase, err)
		}

		callsBeforeReconcile := len(e.mf.Inspect().Calls())
		e.mf.Clock().Advance(24 * time.Hour)

		reconciled, err := e.rec.ReconcileOne(context.Background(), op.ID)
		if err != nil {
			t.Fatalf("ReconcileOne: %v", err)
		}
		if reconciled.Phase != domain.FAILED {
			t.Fatalf("phase = %s, want FAILED", reconciled.Phase)
		}

		links, err := publish.ParseChainLinks(reconciled)
		if err != nil || len(links) != 3 {
			t.Fatalf("ParseChainLinks: %+v err=%v", links, err)
		}
		if links[0].Phase != domain.PUBLISHED {
			t.Errorf("link 0 phase = %s, want PUBLISHED", links[0].Phase)
		}
		if links[1].Phase != domain.FAILED {
			t.Errorf("link 1 phase = %s, want FAILED", links[1].Phase)
		}
		if links[2].Phase != domain.PREPARED {
			t.Errorf("link 2 phase = %s, want PREPARED", links[2].Phase)
		}
		if n := countCallsAfter(e.mf.Inspect().Calls(), callsBeforeReconcile, "threads_create"); n != 0 {
			t.Errorf("CreateContainer calls after unknown = %d, want 0", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 1 {
			t.Errorf("posts usage = %d, want 1 (links 2 & 3 released)", usage.Used)
		}
	})
}

// T-07-08-1
// FR-046 AC1, FR-075 AC1
func TestFlow_Publish2026Types_None(t *testing.T) {
	cases := []struct {
		name      string
		intent    domain.PostIntent
		checkForm func(t *testing.T, form map[string]string)
	}{
		{
			name: "poll",
			intent: domain.PostIntent{
				Text: "favorite language?",
				Poll: &domain.PollSpec{Options: []string{"Go", "Rust", "Zig"}, DurationSeconds: 86400},
			},
			checkForm: func(t *testing.T, form map[string]string) {
				var p map[string]any
				if err := json.Unmarshal([]byte(form["poll_attachment"]), &p); err != nil {
					t.Fatalf("poll_attachment invalid JSON %q: %v", form["poll_attachment"], err)
				}
				if p["option_a"] != "Go" || p["option_b"] != "Rust" || p["option_c"] != "Zig" {
					t.Errorf("poll_attachment = %v", p)
				}
			},
		},
		{
			name: "reply_control",
			intent: domain.PostIntent{
				Text:         "followers only",
				ReplyControl: domain.ReplyControlFollowersOnly,
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["reply_control"] != "followers_only" {
					t.Errorf("reply_control = %q, want followers_only", form["reply_control"])
				}
			},
		},
		{
			name: "topic_tag",
			intent: domain.PostIntent{
				Text:     "about Go",
				TopicTag: "golang",
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["topic_tag"] != "golang" {
					t.Errorf("topic_tag = %q, want golang", form["topic_tag"])
				}
			},
		},
		{
			name: "gif",
			intent: domain.PostIntent{
				Text: "animated reaction",
				GIF:  &domain.GIFRef{Provider: "GIPHY", ID: "gif_007"},
			},
			checkForm: func(t *testing.T, form map[string]string) {
				var g map[string]string
				if err := json.Unmarshal([]byte(form["gif_attachment"]), &g); err != nil {
					t.Fatalf("gif_attachment invalid JSON %q: %v", form["gif_attachment"], err)
				}
				if g["gif_id"] != "gif_007" || g["provider"] != "GIPHY" {
					t.Errorf("gif_attachment = %v", g)
				}
			},
		},
		{
			name: "ghost",
			intent: domain.PostIntent{
				Text:  "ephemeral post",
				Ghost: true,
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["is_ghost_post"] != "true" {
					t.Errorf("is_ghost_post = %q, want true", form["is_ghost_post"])
				}
			},
		},
		{
			name: "spoiler_media",
			intent: domain.PostIntent{
				Text:         "movie scene",
				MediaKind:    domain.MediaKindImage,
				Media:        []domain.MediaRef{{URL: "https://media.example.invalid/scene.jpg", Kind: domain.MediaKindImage}},
				SpoilerMedia: true,
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["is_spoiler_media"] != "true" {
					t.Errorf("is_spoiler_media = %q, want true", form["is_spoiler_media"])
				}
			},
		},
		{
			name: "text_spoilers",
			intent: domain.PostIntent{
				Text:         "the butler did it",
				TextSpoilers: []domain.TextSpoiler{{Offset: 4, Length: 6}},
			},
			checkForm: func(t *testing.T, form map[string]string) {
				var ents []map[string]any
				if err := json.Unmarshal([]byte(form["text_entities"]), &ents); err != nil {
					t.Fatalf("text_entities invalid JSON %q: %v", form["text_entities"], err)
				}
				if len(ents) != 1 || ents[0]["entity_type"] != "spoiler" {
					t.Errorf("text_entities = %v", ents)
				}
			},
		},
		{
			name: "text_attachment",
			intent: domain.PostIntent{
				Text: "see attached essay",
				TextAttachment: &domain.TextAttachment{
					Plaintext: "long essay content",
					LinkURL:   "https://example.com/essay",
					Styling:   []domain.TextStyling{{Offset: 0, Length: 4, Style: "bold"}},
				},
			},
			checkForm: func(t *testing.T, form map[string]string) {
				var att domain.TextAttachment
				if err := json.Unmarshal([]byte(form["text_attachment"]), &att); err != nil {
					t.Fatalf("text_attachment invalid JSON %q: %v", form["text_attachment"], err)
				}
				if att.Plaintext != "long essay content" || att.LinkURL != "https://example.com/essay" {
					t.Errorf("text_attachment = %+v", att)
				}
			},
		},
		{
			name: "is_made_with_ai",
			intent: domain.PostIntent{
				Text:         "ai artwork",
				IsMadeWithAI: true,
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["is_ai_generated"] != "true" {
					t.Errorf("is_ai_generated = %q, want true", form["is_ai_generated"])
				}
			},
		},
		{
			name: "location_id",
			intent: domain.PostIntent{
				Text:       "hello from Paris",
				LocationID: "106078429431815",
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["location_id"] != "106078429431815" {
					t.Errorf("location_id = %q, want 106078429431815", form["location_id"])
				}
			},
		},
		{
			name: "enable_reply_approvals",
			intent: domain.PostIntent{
				Text:                 "curated discussion",
				EnableReplyApprovals: true,
			},
			checkForm: func(t *testing.T, form map[string]string) {
				if form["enable_reply_approvals"] != "true" {
					t.Errorf("enable_reply_approvals = %q, want true", form["enable_reply_approvals"])
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newTestEnv(t, envOpts{seed: "two-accounts"})
				var mu sync.Mutex
				captured := map[string]string{}
				e.mf.Faults().Add(metafake.Fault{
					Endpoint: "threads_create",
					OnRequest: func(req metafake.Request) {
						mu.Lock()
						defer mu.Unlock()
						for k := range req.Form {
							captured[k] = req.Form.Get(k)
						}
					},
				})

				_, approval := prepareAndApprove(t, e, tc.intent)
				op, err := e.exec.Execute(context.Background(), approval)
				if err != nil {
					t.Fatalf("Execute(%s): %v", tc.name, err)
				}
				if op.Phase != domain.PUBLISHED {
					t.Fatalf("phase = %s, want PUBLISHED", op.Phase)
				}

				mu.Lock()
				tc.checkForm(t, captured)
				mu.Unlock()

				posts := e.mf.Inspect().Posts(metafake.OneAccountID)
				if len(posts) != 1 || posts[0].ID != op.MediaID {
					t.Fatalf("inspect.Posts = %+v, want 1 post %q", posts, op.MediaID)
				}

				if tc.name == "enable_reply_approvals" {
					if !posts[0].ReplyApprovals {
						t.Fatalf("expected stored post to have ReplyApprovals=true")
					}
					// Verify a reply from the second account lands in pending_replies (FR-075 AC1).
					ctx := context.Background()
					rcid, err := e.api.CreateContainer(ctx, metafake.SecondAccountToken, metafake.SecondAccountID, threads.CreateContainerRequest{
						MediaType: "TEXT",
						Text:      "awaiting approval",
						ReplyToID: op.MediaID,
					})
					if err != nil {
						t.Fatalf("second account CreateContainer reply: %v", err)
					}
					time.Sleep(10 * time.Second)
					rpid, err := e.api.Publish(ctx, metafake.SecondAccountToken, metafake.SecondAccountID, rcid)
					if err != nil {
						t.Fatalf("second account Publish reply: %v", err)
					}
					pending, err := e.api.PendingReplies(ctx, metafake.OneAccountToken, op.MediaID, threads.PageOptions{Status: "pending"})
					if err != nil {
						t.Fatalf("PendingReplies: %v", err)
					}
					if len(pending.Replies) != 1 || pending.Replies[0].ID != rpid {
						t.Errorf("PendingReplies = %+v, want reply %q", pending.Replies, rpid)
					}
				}
			})
		})
	}
}

// T-07-08-2
// FR-046 AC1
func TestFlow_PublishCombinedTypes_None(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newTestEnv(t, envOpts{})
		captured := map[string]string{}
		e.mf.Faults().Add(metafake.Fault{
			Endpoint: "threads_create",
			OnRequest: func(req metafake.Request) {
				for k := range req.Form {
					captured[k] = req.Form.Get(k)
				}
			},
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:         "combined post",
			TopicTag:     "tech",
			ReplyControl: domain.ReplyControlMentionedOnly,
			IsMadeWithAI: true,
			Poll:         &domain.PollSpec{Options: []string{"yes", "no"}},
		})

		op, err := e.exec.Execute(context.Background(), approval)
		if err != nil || op.Phase != domain.PUBLISHED {
			t.Fatalf("Execute combined: phase=%s err=%v", op.Phase, err)
		}
		if captured["topic_tag"] != "tech" ||
			captured["reply_control"] != "mentioned_only" ||
			captured["is_ai_generated"] != "true" ||
			captured["poll_attachment"] == "" {
			t.Errorf("combined form missing expected params: %+v", captured)
		}
	})
}

// T-07-08-3
// FR-046 AC2
func TestFlow_PublishLocationID_MissingScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		scopesWithoutLocation := []string{
			accounts.ScopeThreadsBasic,
			accounts.ScopeThreadsContentPublish,
		}
		e := newTestEnv(t, envOpts{
			seed:   "account-no-location-scope",
			scopes: scopesWithoutLocation,
		})

		_, approval := prepareAndApprove(t, e, domain.PostIntent{
			Text:       "location without scope",
			LocationID: "loc_999",
		})

		op, err := e.exec.Execute(context.Background(), approval)
		de, ok := errs.As(err)
		if !ok || de.Code != errs.CodeMissingScope {
			t.Fatalf("Execute err = %v, want missing_scope", err)
		}
		if scope, _ := de.Details["scope"].(string); scope != "threads_location_tagging" {
			t.Errorf("details.scope = %q, want threads_location_tagging", scope)
		}
		assertContains(t, de.Hint, "accounts_connect")
		if op.Phase != domain.FAILED {
			t.Errorf("phase = %s, want FAILED", op.Phase)
		}
		if n := len(e.mf.Inspect().Calls()); n != 0 {
			t.Errorf("Meta calls = %d, want 0 when scope missing locally", n)
		}
		usage, _ := e.ledger.Usage(context.Background(), e.acct.ID, domain.BucketPosts)
		if usage.Used != 0 {
			t.Errorf("posts usage = %d, want 0 (released)", usage.Used)
		}
	})
}
