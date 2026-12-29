package tools

var phase1Registry = []Entry{
	{Name: "accounts_connect", Toolset: "accounts", Class: ClassLocal, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "accounts_disconnect", Toolset: "accounts", Class: ClassDestructive, Annotations: Annotations{DestructiveHint: true, IdempotentHint: true}},
	{Name: "accounts_list", Toolset: "accounts", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true}},
	{Name: "accounts_set_default", Toolset: "accounts", Class: ClassLocal, Annotations: Annotations{IdempotentHint: true}},
	{Name: "audit_query", Toolset: "audit", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true}},
	{Name: "ig_business_discovery", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_delete_comment", Toolset: "ig.delete", Class: ClassDestructive, Annotations: Annotations{DestructiveHint: true, IdempotentHint: true, OpenWorldHint: true}},
	{Name: "ig_delete_media", Toolset: "ig.delete", Class: ClassDestructive, Annotations: Annotations{DestructiveHint: true, IdempotentHint: true, OpenWorldHint: true}},
	{Name: "ig_get_hashtag_media", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_get_insights", Toolset: "ig.insights", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_get_media", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_get_quota", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_hide_comment", Toolset: "ig.moderation", Class: ClassWrite, Annotations: Annotations{IdempotentHint: true, OpenWorldHint: true}},
	{Name: "ig_list_collab_invites", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_list_comments", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_list_media", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_list_mentions", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_me", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_publish", Toolset: "ig.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "ig_reply_comment", Toolset: "ig.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "ig_respond_collab_invite", Toolset: "ig.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "ig_search_hashtag", Toolset: "ig.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "ig_toggle_comments", Toolset: "ig.moderation", Class: ClassWrite, Annotations: Annotations{IdempotentHint: true, OpenWorldHint: true}},
	{Name: "inbox_list", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, IdempotentHint: true}},
	{Name: "media_list", Toolset: "media", Class: ClassLocal, Annotations: Annotations{IdempotentHint: true}},
	{Name: "media_release", Toolset: "media", Class: ClassLocal, Annotations: Annotations{IdempotentHint: true, OpenWorldHint: true}},
	{Name: "media_stage", Toolset: "media", Class: ClassLocal, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "operation_cancel", Toolset: "ops", Class: ClassLocal, Annotations: Annotations{IdempotentHint: true}},
	{Name: "operation_confirm", Toolset: "ops", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "operation_get", Toolset: "ops", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true}},
	{Name: "operations_list", Toolset: "ops", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true}},
	{Name: "server_diagnostics", Toolset: "ops", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true}},
	{Name: "threads_delete_post", Toolset: "threads.delete", Class: ClassDestructive, Annotations: Annotations{DestructiveHint: true, IdempotentHint: true, OpenWorldHint: true}},
	{Name: "threads_get_insights", Toolset: "insights", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_get_post", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_get_quota", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_hide_reply", Toolset: "threads.moderation", Class: ClassWrite, Annotations: Annotations{IdempotentHint: true, OpenWorldHint: true}},
	{Name: "threads_list_mentions", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_list_pending_replies", Toolset: "threads.moderation", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_list_posts", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_list_replies", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_lookup_profile", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_me", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_post", Toolset: "threads.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "threads_post_chain", Toolset: "threads.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "threads_reply", Toolset: "threads.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "threads_repost", Toolset: "threads.write", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "threads_review_pending_reply", Toolset: "threads.moderation", Class: ClassWrite, Annotations: Annotations{OpenWorldHint: true}},
	{Name: "threads_search", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_search_locations", Toolset: "threads.read", Class: ClassRead, Annotations: Annotations{ReadOnlyHint: true, OpenWorldHint: true}},
	{Name: "threads_unhide_reply", Toolset: "threads.moderation", Class: ClassWrite, Annotations: Annotations{IdempotentHint: true, OpenWorldHint: true}},
}

// Registry returns every phase 1 tool (architecture section 7.2, minus the 1.1 deferrals),
// whether or not it has a handler yet. Name, toolset, class and annotations are fixed here
// from Wave 0 on.
func Registry() []Entry {
	out := make([]Entry, len(phase1Registry))
	copy(out, phase1Registry)
	return out
}
