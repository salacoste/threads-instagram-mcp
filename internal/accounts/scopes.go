package accounts

import (
	"sort"
	"strings"
)

const (
	ScopeThreadsBasic          = "threads_basic"
	ScopeThreadsContentPublish = "threads_content_publish"
	ScopeThreadsReadReplies    = "threads_read_replies"
	ScopeThreadsKeywordSearch  = "threads_keyword_search"
	ScopeThreadsManageMentions = "threads_manage_mentions"
	ScopeThreadsManageReplies  = "threads_manage_replies"
	ScopeThreadsManageInsights = "threads_manage_insights"
	ScopeThreadsDelete         = "threads_delete"
)

var toolsetScopes = map[string][]string{
	"threads.write": {
		ScopeThreadsContentPublish,
	},
	"threads.read": {
		ScopeThreadsReadReplies,
		ScopeThreadsKeywordSearch,
		ScopeThreadsManageMentions,
	},
	"threads.moderation": {
		ScopeThreadsManageReplies,
	},
	"insights": {
		ScopeThreadsManageInsights,
	},
	"threads.delete": {
		ScopeThreadsDelete,
	},
}

// RequiredScopes returns the sorted, deduplicated minimal Meta Threads OAuth scopes
// required for the enabled toolsets (STORY-03-04, NFR-COMP-2).
// threads_basic is always included.
func RequiredScopes(toolsets []string) []string {
	seen := map[string]struct{}{
		ScopeThreadsBasic: {},
	}
	for _, raw := range toolsets {
		ts := strings.TrimSpace(raw)
		for _, sc := range toolsetScopes[ts] {
			seen[sc] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for sc := range seen {
		out = append(out, sc)
	}
	sort.Strings(out)
	return out
}

// MissingScopes returns the sorted, deduplicated scopes present in required
// that are absent from granted.
func MissingScopes(granted, required []string) []string {
	have := make(map[string]struct{}, len(granted))
	for _, raw := range granted {
		if sc := strings.TrimSpace(raw); sc != "" {
			have[sc] = struct{}{}
		}
	}
	seenMissing := make(map[string]struct{})
	missing := make([]string, 0)
	for _, raw := range required {
		sc := strings.TrimSpace(raw)
		if sc == "" {
			continue
		}
		if _, ok := have[sc]; ok {
			continue
		}
		if _, dup := seenMissing[sc]; dup {
			continue
		}
		seenMissing[sc] = struct{}{}
		missing = append(missing, sc)
	}
	sort.Strings(missing)
	return missing
}
