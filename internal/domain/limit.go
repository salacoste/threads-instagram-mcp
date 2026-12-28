package domain

// LimitSnapshot captures Meta's publishing limit counters and raw config
// returned by GET /{user}/threads_publishing_limit (STORY-08-02) or
// GET /{ig-user-id}/content_publishing_limit (STORY-16-05).
type LimitSnapshot struct {
	QuotaUsage       int    `json:"quota_usage"`
	QuotaTotal       int    `json:"quota_total"`
	QuotaDuration    int    `json:"quota_duration,omitempty"`
	ReplyQuotaUsage  int    `json:"reply_quota_usage"`
	ReplyQuotaTotal  int    `json:"reply_quota_total"`
	DeleteQuotaUsage int    `json:"delete_quota_usage"`
	DeleteQuotaTotal int    `json:"delete_quota_total"`
	ConfigJSON       string `json:"config_json,omitempty"`
}
