package tools_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// T-07-02-1
// FR-046 AC1
// FR-075 AC1
func TestParsePost_2026Types_Valid(t *testing.T) {
	cases := []struct {
		name  string
		dto   tools.PostDTO
		check func(t *testing.T, intent domain.PostIntent)
	}{
		{
			name: "poll",
			dto: tools.PostDTO{
				Text: "Pick one",
				Poll: &tools.PollDTO{Options: []string{"Yes", "No"}, DurationSeconds: 86400},
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.Poll == nil || len(intent.Poll.Options) != 2 {
					t.Fatalf("poll not preserved: %+v", intent.Poll)
				}
			},
		},
		{
			name: "reply_control",
			dto: tools.PostDTO{
				Text:         "Followers only",
				ReplyControl: "followers_only",
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.ReplyControl != domain.ReplyControlFollowersOnly {
					t.Fatalf("reply_control = %q, want followers_only", intent.ReplyControl)
				}
			},
		},
		{
			name: "topic_tag",
			dto: tools.PostDTO{
				Text:     "Go release",
				TopicTag: "golang",
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.TopicTag != "golang" {
					t.Fatalf("topic_tag = %q, want golang", intent.TopicTag)
				}
			},
		},
		{
			name: "gif",
			dto: tools.PostDTO{
				Text: "reaction",
				GIF:  &tools.GIFDTO{Provider: "giphy", ID: "abc123"},
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.GIF == nil || intent.GIF.Provider != "giphy" || intent.GIF.ID != "abc123" {
					t.Fatalf("gif not preserved: %+v", intent.GIF)
				}
			},
		},
		{
			name: "ghost",
			dto: tools.PostDTO{
				Text:  "ephemeral",
				Ghost: true,
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if !intent.Ghost {
					t.Fatalf("ghost = false, want true")
				}
			},
		},
		{
			name: "spoiler_media",
			dto: tools.PostDTO{
				Media:        []tools.MediaDTO{{URL: "https://cdn.example/s.jpg", Kind: "image"}},
				SpoilerMedia: true,
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if !intent.SpoilerMedia || intent.MediaKind != domain.MediaKindImage {
					t.Fatalf("spoiler_media=%v media_kind=%q", intent.SpoilerMedia, intent.MediaKind)
				}
			},
		},
		{
			name: "text_spoilers",
			dto: tools.PostDTO{
				Text:         "Luke is Vader's son",
				TextSpoilers: []tools.TextSpoilerDTO{{Offset: 8, Length: 11}},
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if len(intent.TextSpoilers) != 1 || intent.TextSpoilers[0].Offset != 8 {
					t.Fatalf("text_spoilers = %+v", intent.TextSpoilers)
				}
			},
		},
		{
			name: "text_attachment",
			dto: tools.PostDTO{
				Text: "Summary",
				TextAttachment: &tools.TextAttachmentDTO{
					Plaintext: "Long form body",
					LinkURL:   "https://example.com/article",
					Styling:   []tools.TextStylingDTO{{Offset: 0, Length: 4, Style: "bold"}},
				},
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.TextAttachment == nil || intent.TextAttachment.Plaintext != "Long form body" {
					t.Fatalf("text_attachment = %+v", intent.TextAttachment)
				}
			},
		},
		{
			name: "is_made_with_ai",
			dto: tools.PostDTO{
				Text:         "Generated art",
				IsMadeWithAI: true,
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if !intent.IsMadeWithAI {
					t.Fatalf("is_made_with_ai = false, want true")
				}
			},
		},
		{
			name: "location_id",
			dto: tools.PostDTO{
				Text:       "Checked in",
				LocationID: "loc_42",
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if intent.LocationID != "loc_42" {
					t.Fatalf("location_id = %q, want loc_42", intent.LocationID)
				}
			},
		},
		{
			name: "enable_reply_approvals",
			dto: tools.PostDTO{
				Text:                 "Moderated thread",
				EnableReplyApprovals: true,
			},
			check: func(t *testing.T, intent domain.PostIntent) {
				if !intent.EnableReplyApprovals {
					t.Fatalf("enable_reply_approvals = false, want true")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent, err := tools.ParsePost(tc.dto)
			if err != nil {
				t.Fatalf("ParsePost(%s) unexpected error: %v", tc.name, err)
			}
			if intent.Kind() != domain.KindPost {
				t.Fatalf("Kind() = %q, want %q", intent.Kind(), domain.KindPost)
			}
			tc.check(t, intent)
		})
	}
}

// T-07-02-2
// FR-046 AC1
func TestParsePost_CompatTable_Rejects(t *testing.T) {
	rules := tools.CompatRules()
	if len(rules) == 0 {
		t.Fatal("CompatRules() returned empty slice")
	}

	setFeature := func(dto *tools.PostDTO, feature string) {
		switch feature {
		case "text":
			dto.Text = "hello world"
		case "media":
			dto.Media = []tools.MediaDTO{{URL: "https://cdn.example/1.jpg", Kind: "image"}}
		case "reply_to":
			dto.ReplyTo = "post_99"
		case "poll":
			dto.Poll = &tools.PollDTO{Options: []string{"A", "B"}}
		case "gif":
			dto.GIF = &tools.GIFDTO{Provider: "giphy", ID: "gif_1"}
		case "ghost":
			dto.Ghost = true
		case "spoiler_media":
			dto.SpoilerMedia = true
		case "text_spoilers":
			dto.TextSpoilers = []tools.TextSpoilerDTO{{Offset: 0, Length: 2}}
		case "text_attachment":
			dto.TextAttachment = &tools.TextAttachmentDTO{Plaintext: "long form"}
		default:
			t.Fatalf("unhandled feature %q in compat table test", feature)
		}
	}

	for _, rule := range rules {
		t.Run(rule.First+"_"+string(rule.Kind)+"_"+rule.Second, func(t *testing.T) {
			var dto tools.PostDTO
			switch rule.Kind {
			case tools.CompatConflict:
				setFeature(&dto, rule.First)
				setFeature(&dto, rule.Second)
			case tools.CompatRequires:
				// Set Second without First. Provide fallback text if First is not "text"
				// so the post isn't rejected for being empty.
				setFeature(&dto, rule.Second)
				if rule.First != "text" {
					dto.Text = "fallback"
				}
			default:
				t.Fatalf("unknown rule kind %q", rule.Kind)
			}

			_, err := tools.ParsePost(dto)
			requireInvalidArg(t, err, rule.Second)
		})
	}
}

// T-07-02-3
// FR-046 AC1
func TestParsePost_2026Types_Limits(t *testing.T) {
	t.Run("text_attachment_10000_ok", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			TextAttachment: &tools.TextAttachmentDTO{Plaintext: strings.Repeat("a", 10000)},
		})
		if err != nil {
			t.Fatalf("10000 chars unexpected error: %v", err)
		}
	})

	t.Run("text_attachment_10001_rejected", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			TextAttachment: &tools.TextAttachmentDTO{Plaintext: strings.Repeat("a", 10001)},
		})
		e := requireInvalidArg(t, err, "text_attachment.plaintext")
		if gotLimit, _ := e.Details["limit"].(int); gotLimit != 10000 {
			t.Fatalf("details.limit = %v, want 10000", e.Details["limit"])
		}
	})

	t.Run("two_topic_tags_array_rejected", func(t *testing.T) {
		var dto tools.PostDTO
		if err := json.Unmarshal([]byte(`{"text":"hi","topic_tag":["a","b"]}`), &dto); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		_, err := tools.ParsePost(dto)
		requireInvalidArg(t, err, "topic_tag")
	})

	t.Run("topic_tag_forbidden_chars_rejected", func(t *testing.T) {
		for _, bad := range []string{"foo.bar", "foo&bar"} {
			_, err := tools.ParsePost(tools.PostDTO{Text: "hi", TopicTag: tools.TopicTagField(bad)})
			requireInvalidArg(t, err, "topic_tag")
		}
	})

	t.Run("poll_5_options_rejected", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			Text: "vote",
			Poll: &tools.PollDTO{Options: []string{"1", "2", "3", "4", "5"}},
		})
		requireInvalidArg(t, err, "poll.options")
	})

	t.Run("overlapping_text_spoilers_rejected", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			Text: "0123456789",
			TextSpoilers: []tools.TextSpoilerDTO{
				{Offset: 1, Length: 4},
				{Offset: 3, Length: 3},
			},
		})
		requireInvalidArg(t, err, "text_spoilers")
	})

	t.Run("geo_gating_rejected_d06", func(t *testing.T) {
		var dto tools.PostDTO
		if err := json.Unmarshal([]byte(`{"text":"hi","geo_gating":{"allowed_countries":["US"]}}`), &dto); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		intent, err := tools.ParsePost(dto)
		e := requireInvalidArg(t, err, "geo_gating")
		if e.Hint != "not supported in 1.0" {
			t.Fatalf("hint = %q, want %q", e.Hint, "not supported in 1.0")
		}
		if intent.Text != "" {
			t.Fatalf("expected zero PostIntent on error, got %+v", intent)
		}
	})
}

// T-07-02-4
// FR-044 AC1
func TestParseReplyRepostQuote_Kinds(t *testing.T) {
	t.Run("reply_ok", func(t *testing.T) {
		intent, err := tools.ParseReply(tools.ReplyDTO{
			ReplyTo: "post_123",
			Text:    "agree!",
		})
		if err != nil {
			t.Fatalf("ParseReply unexpected error: %v", err)
		}
		if intent.Kind() != domain.KindReply {
			t.Fatalf("Kind() = %q, want %q", intent.Kind(), domain.KindReply)
		}
		if intent.ReplyTo != "post_123" {
			t.Fatalf("ReplyTo = %q, want post_123", intent.ReplyTo)
		}
	})

	t.Run("reply_missing_target", func(t *testing.T) {
		_, err := tools.ParseReply(tools.ReplyDTO{Text: "orphan"})
		requireInvalidArg(t, err, "reply_to")
	})

	t.Run("repost_ok", func(t *testing.T) {
		intent, err := tools.ParseRepost(tools.RepostDTO{PostID: "post_456"})
		if err != nil {
			t.Fatalf("ParseRepost unexpected error: %v", err)
		}
		if intent.Kind() != domain.KindRepost {
			t.Fatalf("Kind() = %q, want %q", intent.Kind(), domain.KindRepost)
		}
		if intent.PostID != "post_456" {
			t.Fatalf("PostID = %q, want post_456", intent.PostID)
		}
	})

	t.Run("repost_with_text_rejected", func(t *testing.T) {
		_, err := tools.ParseRepost(tools.RepostDTO{PostID: "post_456", Text: "not allowed"})
		requireInvalidArg(t, err, "text")
	})

	t.Run("repost_with_media_rejected", func(t *testing.T) {
		_, err := tools.ParseRepost(tools.RepostDTO{
			PostID: "post_456",
			Media:  []tools.MediaDTO{{URL: "https://cdn.example/1.jpg", Kind: "image"}},
		})
		requireInvalidArg(t, err, "media")
	})

	t.Run("quote_kind", func(t *testing.T) {
		intent, err := tools.ParsePost(tools.PostDTO{
			Text:        "great thread",
			QuotePostID: "post_789",
		})
		if err != nil {
			t.Fatalf("ParsePost(quote) unexpected error: %v", err)
		}
		if intent.Kind() != domain.KindQuote {
			t.Fatalf("Kind() = %q, want %q", intent.Kind(), domain.KindQuote)
		}
	})
}

// T-07-02-5
// FR-045 AC1
func TestParseChain_ValidatesAllLinksFirst(t *testing.T) {
	t.Run("3_links_bad_link_3", func(t *testing.T) {
		intent, err := tools.ParseChain(tools.ChainDTO{
			Links: []tools.PostDTO{
				{Text: "link 1"},
				{Text: "link 2"},
				{Text: strings.Repeat("x", 501)},
			},
		})
		requireInvalidArg(t, err, "links[2].text")
		if len(intent.Links) != 0 {
			t.Fatalf("expected no partial intent on error, got %d links", len(intent.Links))
		}
	})

	t.Run("1_link_rejected", func(t *testing.T) {
		_, err := tools.ParseChain(tools.ChainDTO{
			Links: []tools.PostDTO{{Text: "only one"}},
		})
		requireInvalidArg(t, err, "links")
	})

	t.Run("21_links_rejected", func(t *testing.T) {
		links := make([]tools.PostDTO, 21)
		for i := range links {
			links[i] = tools.PostDTO{Text: "step"}
		}
		_, err := tools.ParseChain(tools.ChainDTO{Links: links})
		requireInvalidArg(t, err, "links")
	})

	t.Run("link_2_reply_to_rejected", func(t *testing.T) {
		_, err := tools.ParseChain(tools.ChainDTO{
			Links: []tools.PostDTO{
				{Text: "link 1", ReplyTo: "parent_1"},
				{Text: "link 2", ReplyTo: "parent_2"},
			},
		})
		requireInvalidArg(t, err, "links[1].reply_to")
	})

	t.Run("link_2_quote_post_id_rejected", func(t *testing.T) {
		_, err := tools.ParseChain(tools.ChainDTO{
			Links: []tools.PostDTO{
				{Text: "link 1", QuotePostID: "quote_1"},
				{Text: "link 2", QuotePostID: "quote_2"},
			},
		})
		requireInvalidArg(t, err, "links[1].quote_post_id")
	})
}

// T-07-02-6
// FR-045 AC1
func TestParseChain_SingleDigest(t *testing.T) {
	chain1, err := tools.ParseChain(tools.ChainDTO{
		Links: []tools.PostDTO{
			{Text: "First post"},
			{Text: "Second post"},
			{Text: "Third post"},
		},
	})
	if err != nil {
		t.Fatalf("ParseChain(chain1) unexpected error: %v", err)
	}
	if chain1.Kind() != domain.KindChain {
		t.Fatalf("Kind() = %q, want %q", chain1.Kind(), domain.KindChain)
	}

	chain2, err := tools.ParseChain(tools.ChainDTO{
		Links: []tools.PostDTO{
			{Text: "First post"},
			{Text: "Second post (edited)"},
			{Text: "Third post"},
		},
	})
	if err != nil {
		t.Fatalf("ParseChain(chain2) unexpected error: %v", err)
	}

	d1, err := domain.Digest(chain1)
	if err != nil {
		t.Fatalf("Digest(chain1): %v", err)
	}
	d2, err := domain.Digest(chain2)
	if err != nil {
		t.Fatalf("Digest(chain2): %v", err)
	}
	if d1 == "" || d2 == "" {
		t.Fatalf("expected non-empty digests: d1=%q d2=%q", d1, d2)
	}
	if d1 == d2 {
		t.Fatalf("expected digest to change when link 2 text changes, both were %q", d1)
	}
}

// T-07-02-7
// FR-046 AC1
func TestCatalog_CompatTableGolden(t *testing.T) {
	goldenPath := filepath.Join("testdata", "compat.golden.json")
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read %s: %v", goldenPath, err)
	}

	got, err := json.MarshalIndent(tools.CompatRules(), "", "  ")
	if err != nil {
		t.Fatalf("marshal CompatRules: %v", err)
	}
	got = append(got, '\n')

	if !bytes.Equal(got, want) {
		t.Fatalf("CompatRules() does not match %s:\ngot:\n%s\nwant:\n%s", goldenPath, got, want)
	}
}

func TestParsePost_Wave7B_CrossreshareAndGeoGating(t *testing.T) {
	t.Run("crossreshare_to_ig_ok", func(t *testing.T) {
		intent, err := tools.ParsePost(tools.PostDTO{
			Text:             "hello",
			CrossreshareToIG: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intent.CrossreshareToIG || intent.CrossreshareToIGDarkMode {
			t.Fatalf("got crossreshare=%v dark=%v, want true/false", intent.CrossreshareToIG, intent.CrossreshareToIGDarkMode)
		}
	})

	t.Run("crossreshare_to_ig_dark_mode_ok", func(t *testing.T) {
		intent, err := tools.ParsePost(tools.PostDTO{
			Text:                     "hello",
			CrossreshareToIG:         true,
			CrossreshareToIGDarkMode: true,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !intent.CrossreshareToIG || !intent.CrossreshareToIGDarkMode {
			t.Fatalf("got crossreshare=%v dark=%v, want true/true", intent.CrossreshareToIG, intent.CrossreshareToIGDarkMode)
		}
	})

	t.Run("crossreshare_dark_mode_without_crossreshare_rejected", func(t *testing.T) {
		_, err := tools.ParsePost(tools.PostDTO{
			Text:                     "hello",
			CrossreshareToIGDarkMode: true,
		})
		requireInvalidArg(t, err, "crossreshare_to_ig_dark_mode")
	})

	t.Run("allowlisted_country_codes_valid_and_deduped", func(t *testing.T) {
		intent, err := tools.ParsePost(tools.PostDTO{
			Text:                    "hello",
			AllowlistedCountryCodes: []string{"US", "DE", "US"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(intent.AllowlistedCountryCodes) != 2 || intent.AllowlistedCountryCodes[0] != "US" || intent.AllowlistedCountryCodes[1] != "DE" {
			t.Fatalf("AllowlistedCountryCodes = %v, want [US DE]", intent.AllowlistedCountryCodes)
		}
	})

	t.Run("allowlisted_country_codes_50_ok_51_rejected", func(t *testing.T) {
		codes := make([]string, 50)
		for i := range codes {
			codes[i] = string([]byte{byte('A' + i/26), byte('A' + i%26)})
		}
		if _, err := tools.ParsePost(tools.PostDTO{Text: "hello", AllowlistedCountryCodes: codes}); err != nil {
			t.Fatalf("50 codes unexpected error: %v", err)
		}

		codes51 := append(append([]string(nil), codes...), "ZZ")
		_, err := tools.ParsePost(tools.PostDTO{Text: "hello", AllowlistedCountryCodes: codes51})
		e := requireInvalidArg(t, err, "allowlisted_country_codes")
		if gotLimit, _ := e.Details["limit"].(int); gotLimit != 50 {
			t.Fatalf("details.limit = %v, want 50", e.Details["limit"])
		}
	})

	t.Run("allowlisted_country_codes_invalid_format_rejected", func(t *testing.T) {
		for _, bad := range []string{"USA", "us", "U1", "", "U"} {
			_, err := tools.ParsePost(tools.PostDTO{
				Text:                    "hello",
				AllowlistedCountryCodes: []string{bad},
			})
			requireInvalidArg(t, err, "allowlisted_country_codes[0]")
		}
	})
}
