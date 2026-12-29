package metafake

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// fixture is one testdata/fixtures/threads/*.json file. The fake keys fixtures by file name
// (without .json), so error fixtures are found by name whatever their _endpoint says.
type fixture struct {
	name     string
	endpoint string
	status   int
	body     map[string]any
}

// requiredFixtures are the fixtures the fake renders responses from. New fails the test when one is missing.
var requiredFixtures = []string{
	"me", "threads_create", "threads_publish", "container_status", "threads_list", "thread_get",
	"replies", "conversation", "mentions", "manage_reply", "delete", "keyword_search",
	"insights_media", "insights_user", "publishing_limit", "oauth_access_token", "oauth_code_used",
	"exchange_long_lived", "refresh_access_token", "debug_token_valid", "debug_token_no_grant",
	"webhook_replies", "webhook_mentions", "webhook_publish", "webhook_delete",
	"repost", "pending_replies", "manage_pending_reply", "pending_reply_not_found", "missing_permission",
	"error_token_expired", "error_container_not_ready", "error_container_download_failed",
	"error_invalid_param", "error_internal",
	"error_private_profile", "error_under_18", "error_account_ineligible",
	"error_rate_limit_4", "error_rate_limit_17", "error_rate_limit_32", "error_rate_limit_613",
}

// requiredIGFixtures are the Instagram fixtures under testdata/fixtures/instagram/ (keyed with "ig/").
var requiredIGFixtures = []string{
	"ig/me_professional",
	"ig/unified/assigned_instagram_accounts",
	"ig/unified/debug_token_suat",
	"ig/fb_login_page/me_accounts_pages",
	"ig/fb_login_page/page_instagram_business_account",
	"ig/ig_login/token_exchange",
	"ig/ig_login/refresh_access_token",
	"ig/media_list_page1",
	"ig/media_list_page2",
	"ig/media_list_reel_no_media_url",
	"ig/container_create_image",
	"ig/carousel_child_container",
	"ig/carousel_parent_container",
	"ig/reels_container_create",
	"ig/stories_container_create",
	"ig/publish_video_as_reels",
	"ig/container_status_in_progress",
	"ig/container_status_finished",
	"ig/container_status_published",
	"ig/container_status_error",
	"ig/container_status_expired",
	"ig/media_publish_ok",
	"ig/media_publish_repeat_same_creation_id",
	"ig/media_get_permalink",
	"ig/content_publishing_limit",
	"ig/publishing_limit_after_carousel_and_story",
	"ig/errors/personal_account_error_10",
	"ig/errors/oauth_wrong_host_190",
	"ig/errors/image_png_rejected",
	"ig/errors/carousel_21_children",
	"ig/errors/stories_caption",
	"ig/comments_list_page1",
	"ig/comments_list_page2",
	"ig/comment_replies_list",
	"ig/comment_reply_create",
	"ig/comment_hide",
	"ig/comment_unhide",
	"ig/comment_delete",
	"ig/error_comment_not_found",
	"ig/error_comments_permission",
	"ig/media_insights",
	"ig/user_insights_day",
	"ig/error_insights_metric",
	"ig/messaging/conversations_page1",
	"ig/messaging/conversation_messages",
	"ig/messaging/send_ok",
	"ig/messaging/error_dm_no_user_message",
	"ig/messaging/error_dm_outside_window",
	"ig/messaging/error_dm_access_disabled",
	"ig/messaging/error_dm_rate_limited",
	"ig/messaging/webhook_messages",
	"ig/messaging/webhook_messages_echo",
	"ig/messaging/private_reply_ok",
	"ig/business_discovery_ok",
	"ig/hashtag_search",
	"ig/hashtag_media",
	"ig/mentions_tags",
	"ig/collab_invites_ok",
	"ig/media_delete_ok",
}

// requiredOEmbedFixtures are the official Meta oEmbed fixtures under testdata/fixtures/oembed/ (keyed with "oembed/").
var requiredOEmbedFixtures = []string{
	"oembed/instagram_ok",
	"oembed/instagram_injection",
	"oembed/threads_ok",
	"oembed/error_oembed_read_required",
}

// requiredAdLibraryFixtures are the official Meta Ad Library fixtures under testdata/fixtures/adlibrary/ (keyed with "adlibrary/").
var requiredAdLibraryFixtures = []string{
	"adlibrary/search_ok",
	"adlibrary/ad_injection_creative",
}

var (
	fixturesOnce sync.Once
	fixturesSet  map[string]*fixture
	fixturesErr  error
)

// fixtures loads the starter set once per process. Fixtures are read-only after loading;
// every use goes through clone.
func fixtures() (map[string]*fixture, error) {
	fixturesOnce.Do(func() {
		dir, err := fixtureDir()
		if err != nil {
			fixturesErr = err
			return
		}
		fixturesSet, fixturesErr = loadFixtureDir(dir)
		if fixturesErr != nil {
			return
		}
		var missing []string
		for _, n := range requiredFixtures {
			if fixturesSet[n] == nil {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			fixturesErr = fmt.Errorf("metafake: fixtures missing in %s: %s", dir, strings.Join(missing, ", "))
			return
		}
		igDir := filepath.Join(filepath.Dir(dir), "instagram")
		if isDir(igDir) {
			igSet, err := loadFixtureTree(igDir, "ig/")
			if err != nil {
				fixturesErr = err
				return
			}
			for k, v := range igSet {
				fixturesSet[k] = v
			}
		}
		var missingIG []string
		for _, n := range requiredIGFixtures {
			if fixturesSet[n] == nil {
				missingIG = append(missingIG, n)
			}
		}
		if len(missingIG) > 0 {
			fixturesErr = fmt.Errorf("metafake: IG fixtures missing in %s: %s", igDir, strings.Join(missingIG, ", "))
			return
		}
		oembedDir := filepath.Join(filepath.Dir(dir), "oembed")
		if isDir(oembedDir) {
			oembedSet, err := loadFixtureTree(oembedDir, "oembed/")
			if err != nil {
				fixturesErr = err
				return
			}
			for k, v := range oembedSet {
				fixturesSet[k] = v
			}
		}
		var missingOEmbed []string
		for _, n := range requiredOEmbedFixtures {
			if fixturesSet[n] == nil {
				missingOEmbed = append(missingOEmbed, n)
			}
		}
		if len(missingOEmbed) > 0 {
			fixturesErr = fmt.Errorf("metafake: oEmbed fixtures missing in %s: %s", oembedDir, strings.Join(missingOEmbed, ", "))
			return
		}
		adLibDir := filepath.Join(filepath.Dir(dir), "adlibrary")
		if isDir(adLibDir) {
			adLibSet, err := loadFixtureTree(adLibDir, "adlibrary/")
			if err != nil {
				fixturesErr = err
				return
			}
			for k, v := range adLibSet {
				fixturesSet[k] = v
			}
		}
		var missingAdLib []string
		for _, n := range requiredAdLibraryFixtures {
			if fixturesSet[n] == nil {
				missingAdLib = append(missingAdLib, n)
			}
		}
		if len(missingAdLib) > 0 {
			fixturesErr = fmt.Errorf("metafake: Ad Library fixtures missing in %s: %s", adLibDir, strings.Join(missingAdLib, ", "))
		}
	})
	return fixturesSet, fixturesErr
}

// fixtureDir finds testdata/fixtures/threads of this module: next to this source file first,
// then by walking up from the working directory to the directory holding go.mod.
func fixtureDir() (string, error) {
	rel := filepath.Join("testdata", "fixtures", "threads")
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		d := filepath.Join(filepath.Dir(file), "..", rel)
		if isDir(d) {
			return d, nil
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("metafake: locate fixtures: %w", err)
	}
	for dir := wd; ; {
		if isDir(filepath.Join(dir, rel)) && isFile(filepath.Join(dir, "go.mod")) {
			return filepath.Join(dir, rel), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("metafake: testdata/fixtures/threads not found next to the metafake source or above the working directory")
}

func isDir(p string) bool  { st, err := os.Stat(p); return err == nil && st.IsDir() }
func isFile(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

func loadFixtureDir(dir string) (map[string]*fixture, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	out := make(map[string]*fixture, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var env struct {
			Endpoint string          `json:"_endpoint"`
			Status   int             `json:"_status"`
			Body     json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return nil, fmt.Errorf("metafake: fixture %s: %w", filepath.Base(p), err)
		}
		body, err := decodeObject(env.Body)
		if err != nil {
			return nil, fmt.Errorf("metafake: fixture %s body: %w", filepath.Base(p), err)
		}
		name := strings.TrimSuffix(filepath.Base(p), ".json")
		out[name] = &fixture{name: name, endpoint: env.Endpoint, status: env.Status, body: body}
	}
	return out, nil
}

func loadFixtureTree(root, prefix string) (map[string]*fixture, error) {
	out := make(map[string]*fixture)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var env struct {
			Endpoint string          `json:"_endpoint"`
			Status   int             `json:"_status"`
			Body     json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return fmt.Errorf("metafake: fixture %s: %w", p, err)
		}
		body, err := decodeObject(env.Body)
		if err != nil {
			return fmt.Errorf("metafake: fixture %s body: %w", p, err)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		name := prefix + strings.TrimSuffix(filepath.ToSlash(rel), ".json")
		out[name] = &fixture{name: name, endpoint: env.Endpoint, status: env.Status, body: body}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// decodeObject decodes a JSON object keeping numbers as json.Number.
func decodeObject(b []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var m map[string]any
	if err := d.Decode(&m); err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("not a JSON object")
	}
	return m, nil
}

// clone deep-copies a decoded JSON value.
func clone(v any) any {
	switch x := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(x))
		for k, e := range x {
			m[k] = clone(e)
		}
		return m
	case []any:
		s := make([]any, len(x))
		for i, e := range x {
			s[i] = clone(e)
		}
		return s
	default:
		return v
	}
}

func cloneMap(m map[string]any) map[string]any { return clone(m).(map[string]any) }

// set writes m[key] only when the fixture already has that key: rendering never adds keys.
func set(m map[string]any, key string, v any) {
	if _, ok := m[key]; ok {
		m[key] = v
	}
}

// obj returns m[key] as an object, or nil.
func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

// firstItem returns a copy of data[0] of a list fixture body: the template of one list item.
func firstItem(body map[string]any) map[string]any {
	data, _ := body["data"].([]any)
	if len(data) == 0 {
		return map[string]any{}
	}
	item, _ := data[0].(map[string]any)
	return cloneMap(item)
}

// encodeJSON renders v with sorted object keys and without HTML escaping.
func encodeJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		panic(fmt.Sprintf("metafake: encode response: %v", err))
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}
