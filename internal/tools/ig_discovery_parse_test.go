package tools_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

func TestNormalizeIGHashtag(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{in: "travel", want: "travel"},
		{in: "#Travel", want: "travel"},
		{in: "#Москва", want: "москва"},
		{in: "#東京", want: "東京"},
		{in: "#kıbrıs", want: "kıbrıs"},
		{in: "#cafe\u0301", want: "caf\u00e9"}, // NFD -> NFC
		{in: "caf\u00e9", want: "caf\u00e9"},   // already NFC
		{in: "#GoLang2026", want: "golang2026"},
	}
	for _, tc := range valid {
		got, err := tools.NormalizeIGHashtag(tc.in)
		if err != nil {
			t.Errorf("NormalizeIGHashtag(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeIGHashtag(%q) = %q (%x), want %q (%x)", tc.in, got, []byte(got), tc.want, []byte(tc.want))
		}
	}

	invalid := []struct {
		name string
		in   string
	}{
		{name: "empty", in: ""},
		{name: "hash_only", in: "#"},
		{name: "double_hash", in: "##double"},
		{name: "embedded_hash", in: "foo#bar"},
		{name: "space", in: "foo bar"},
		{name: "leading_space", in: " travel"},
		{name: "nbsp", in: "foo\u00A0bar"},
		{name: "tab", in: "foo\tbar"},
		{name: "newline", in: "foo\nbar"},
		{name: "nul_control", in: "foo\x00bar"},
		{name: "del_control", in: "foo\x7fbar"},
		{name: "zwsp_200B", in: "foo\u200Bbar"},
		{name: "zwnj_200C", in: "foo\u200Cbar"},
		{name: "zwj_200D", in: "foo\u200Dbar"},
		{name: "lrm_200E", in: "foo\u200Ebar"},
		{name: "rlm_200F", in: "foo\u200Fbar"},
		{name: "bom_FEFF", in: "\uFEFFtravel"},
		{name: "word_joiner_2060", in: "foo\u2060bar"},
		{name: "soft_hyphen_00AD", in: "foo\u00ADbar"},
		{name: "bidi_override_202E", in: "foo\u202Ebar"},
		{name: "invalid_utf8", in: string([]byte{0xff, 0xfe})},
		{name: "too_long", in: strings.Repeat("a", 101)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tools.NormalizeIGHashtag(tc.in)
			if err == nil {
				t.Fatalf("NormalizeIGHashtag(%q) = %q, want invalid_argument", tc.in, got)
			}
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeInvalidArgument {
				t.Errorf("err = %v, want invalid_argument", err)
			}
		})
	}
}

func TestParseIGBusinessDiscoveryArgs(t *testing.T) {
	acct := domain.AccountID("acct_1")
	cur := tools.EncodeIGCursor(acct, "AFTER_TOK")

	got, err := tools.ParseIGBusinessDiscoveryArgs(
		json.RawMessage(`{"username":"@Competitor.One_2","media_limit":5,"cursor":"`+cur+`","account":"main"}`),
		acct,
	)
	if err != nil {
		t.Fatalf("ParseIGBusinessDiscoveryArgs valid: %v", err)
	}
	if got.Username != "Competitor.One_2" || got.MediaLimit != 5 || got.Cursor != "AFTER_TOK" || got.Account != "main" {
		t.Errorf("got = %+v", got)
	}

	// Default media_limit is 10, media_limit=0 is allowed.
	def, err := tools.ParseIGBusinessDiscoveryArgs(json.RawMessage(`{"username":"demo"}`), "")
	if err != nil || def.MediaLimit != 10 {
		t.Fatalf("default media_limit: got=%+v err=%v", def, err)
	}
	zero, err := tools.ParseIGBusinessDiscoveryArgs(json.RawMessage(`{"username":"demo","media_limit":0}`), "")
	if err != nil || zero.MediaLimit != 0 {
		t.Fatalf("zero media_limit: got=%+v err=%v", zero, err)
	}

	// Invalid cases.
	for _, raw := range []string{
		`{}`,
		`{"username":"@"}`,
		`{"username":"bad user"}`,
		`{"username":"` + strings.Repeat("a", 31) + `"}`,
		`{"username":"demo","media_limit":-1}`,
		`{"username":"demo","media_limit":51}`,
		`{"username":"demo","cursor":"not-valid-base64!"}`,
	} {
		if _, err := tools.ParseIGBusinessDiscoveryArgs(json.RawMessage(raw), acct); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}

	// Foreign-account cursor rejected.
	if _, err := tools.ParseIGBusinessDiscoveryArgs(
		json.RawMessage(`{"username":"demo","cursor":"`+cur+`"}`),
		domain.AccountID("acct_other"),
	); err == nil {
		t.Errorf("expected error for foreign-account cursor")
	}
}

func TestParseIGGetMediaArgs(t *testing.T) {
	got, err := tools.ParseIGGetMediaArgs(json.RawMessage(`{"media_id":"17900000000030001","account":"work"}`))
	if err != nil {
		t.Fatalf("ParseIGGetMediaArgs: %v", err)
	}
	if got.MediaID != "17900000000030001" || got.Account != "work" {
		t.Errorf("got = %+v", got)
	}

	for _, raw := range []string{`{}`, `{"media_id":""}`, `{"media_id":"123{id}"}`, `{"media_id":"123","unknown":true}`} {
		if _, err := tools.ParseIGGetMediaArgs(json.RawMessage(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestParseIGSearchHashtagArgs(t *testing.T) {
	got, err := tools.ParseIGSearchHashtagArgs(json.RawMessage(`{"q":"#Москва","account":"biz"}`))
	if err != nil {
		t.Fatalf("ParseIGSearchHashtagArgs: %v", err)
	}
	if got.NormalizedTag != "москва" || got.Account != "biz" {
		t.Errorf("got = %+v", got)
	}
	if _, err := tools.ParseIGSearchHashtagArgs(json.RawMessage(`{"q":"foo\u200Bbar"}`)); err == nil {
		t.Errorf("expected error for zero-width spoof char")
	}
}

func TestParseIGGetHashtagMediaArgs(t *testing.T) {
	acct := domain.AccountID("acct_1")
	cur := tools.EncodeIGCursor(acct, "HT_CUR")

	got, err := tools.ParseIGGetHashtagMediaArgs(
		json.RawMessage(`{"hashtag_id":"17843857450040591","kind":"recent","limit":15,"cursor":"`+cur+`"}`),
		acct,
	)
	if err != nil {
		t.Fatalf("ParseIGGetHashtagMediaArgs: %v", err)
	}
	if got.Kind != "recent" || got.Limit != 15 || got.Cursor != "HT_CUR" {
		t.Errorf("got = %+v", got)
	}

	// Default kind="top", limit=25; edge alias accepted.
	def, err := tools.ParseIGGetHashtagMediaArgs(json.RawMessage(`{"hashtag_id":"17843857450040591"}`), "")
	if err != nil || def.Kind != "top" || def.Limit != 25 {
		t.Fatalf("defaults: got=%+v err=%v", def, err)
	}
	edge, err := tools.ParseIGGetHashtagMediaArgs(json.RawMessage(`{"hashtag_id":"17843857450040591","edge":"recent"}`), "")
	if err != nil || edge.Kind != "recent" {
		t.Fatalf("edge alias: got=%+v err=%v", edge, err)
	}

	for _, raw := range []string{
		`{}`,
		`{"hashtag_id":"123","kind":"popular"}`,
		`{"hashtag_id":"123","kind":"top","edge":"recent"}`,
		`{"hashtag_id":"123","limit":0}`,
		`{"hashtag_id":"123","limit":51}`,
	} {
		if _, err := tools.ParseIGGetHashtagMediaArgs(json.RawMessage(raw), acct); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestParseIGListMentionsArgs(t *testing.T) {
	acct := domain.AccountID("acct_1")
	cur := tools.EncodeIGCursor(acct, "TAGS_CUR")

	tags, err := tools.ParseIGListMentionsArgs(
		json.RawMessage(`{"media_type":"video","since":"2026-12-01T00:00:00Z","until":"2026-12-31T00:00:00Z","limit":10,"cursor":"`+cur+`"}`),
		acct,
	)
	if err != nil {
		t.Fatalf("tags mode: %v", err)
	}
	if tags.Mode != "tags" || tags.MediaType != "VIDEO" || tags.Limit != 10 || tags.Cursor != "TAGS_CUR" {
		t.Errorf("tags = %+v", tags)
	}

	mm, err := tools.ParseIGListMentionsArgs(json.RawMessage(`{"mode":"mentioned_media","media_id":"17900000000050002"}`), "")
	if err != nil || mm.Mode != "mentioned_media" || mm.MediaID != "17900000000050002" {
		t.Fatalf("mentioned_media: got=%+v err=%v", mm, err)
	}

	mc, err := tools.ParseIGListMentionsArgs(json.RawMessage(`{"mode":"mentioned_comment","comment_id":"17900000000050003"}`), "")
	if err != nil || mc.Mode != "mentioned_comment" || mc.CommentID != "17900000000050003" {
		t.Fatalf("mentioned_comment: got=%+v err=%v", mc, err)
	}

	for _, raw := range []string{
		`{"mode":"unknown"}`,
		`{"mode":"tags","media_id":"123"}`,
		`{"mode":"tags","comment_id":"123"}`,
		`{"mode":"tags","media_type":"REEL"}`,
		`{"mode":"tags","since":"2026-12-31T00:00:00Z","until":"2026-12-01T00:00:00Z"}`,
		`{"mode":"tags","limit":51}`,
		`{"mode":"mentioned_media"}`,
		`{"mode":"mentioned_media","media_id":"123","comment_id":"456"}`,
		`{"mode":"mentioned_comment"}`,
		`{"mode":"mentioned_comment","comment_id":"456","media_id":"123"}`,
	} {
		if _, err := tools.ParseIGListMentionsArgs(json.RawMessage(raw), acct); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}
