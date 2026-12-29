package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	mediaKitTopDemographics = 3
	mediaKitTopPosts        = 5
	privacyFloorNoteText    = "Audience demographics require at least 100 followers (Meta privacy floor)."
)

// MediaKitAccountInput provides per-account stats, demographics, and 30d/90d posts for BuildMediaKit.
type MediaKitAccountInput struct {
	Account        AccountTarget
	FollowersCount int
	MediaCount     int
	Demographics   *Demographics
	Posts30d       []MediaMetric
	Posts90d       []MediaMetric
}

// MediaKitInput configures BuildMediaKit across one or more accounts (e.g. Threads + Instagram).
type MediaKitInput struct {
	CreatorName     string
	Accounts        []MediaKitAccountInput
	GeneratedAt     time.Time
	IncludeMarkdown bool
}

// MediaKitAccountSummary holds the summarized profile, top-3 demographics, and 30d/90d stats
// for one account inside a MediaKit.
type MediaKitAccountSummary struct {
	AccountID            string        `json:"account_id"`
	Username             string        `json:"username"`
	Platform             string        `json:"platform"`
	FollowersCount       int           `json:"followers_count"`
	MediaCount           int           `json:"media_count"`
	Demographics         *Demographics `json:"demographics,omitempty"`
	Stats30d             []FormatStats `json:"stats_30d"`
	Stats90d             []FormatStats `json:"stats_90d"`
	AvgEngagementRate30d float64       `json:"avg_engagement_rate_30d"`
	AvgEngagementRate90d float64       `json:"avg_engagement_rate_90d"`
}

// MediaKit is the unified brand-sponsorship media kit output of BuildMediaKit.
type MediaKit struct {
	CreatorName     string                   `json:"creator_name,omitempty"`
	GeneratedAt     string                   `json:"generated_at,omitempty"`
	TotalFollowers  int                      `json:"total_followers"`
	TotalMediaCount int                      `json:"total_media_count"`
	Accounts        []MediaKitAccountSummary `json:"accounts"`
	TopPosts        []RankedPost             `json:"top_posts"`
	Markdown        string                   `json:"markdown,omitempty"`
}

// BuildMediaKit combines one or more accounts (e.g., Threads + Instagram) into a unified
// brand-sponsorship Media Kit with top-3 demographic buckets, 30d & 90d format performance,
// top 5 posts with sanitized captions & permalinks, and optional ready-to-paste Markdown.
func BuildMediaKit(in MediaKitInput) MediaKit {
	kit := MediaKit{
		CreatorName: SanitizeMarkdownText(in.CreatorName, 80),
		Accounts:    make([]MediaKitAccountSummary, 0, len(in.Accounts)),
		TopPosts:    []RankedPost{},
	}
	if !in.GeneratedAt.IsZero() {
		kit.GeneratedAt = in.GeneratedAt.UTC().Format(time.RFC3339)
	}

	seenPosts := make(map[string]MediaMetric)

	for _, acctIn := range in.Accounts {
		kit.TotalFollowers += acctIn.FollowersCount
		kit.TotalMediaCount += acctIn.MediaCount

		posts30 := normalizePlatformPosts(acctIn.Posts30d, acctIn.Account.Platform)
		posts90 := normalizePlatformPosts(acctIn.Posts90d, acctIn.Account.Platform)
		if len(posts90) == 0 && len(posts30) > 0 {
			posts90 = posts30
		}

		for _, p := range posts30 {
			key := p.Platform + ":" + p.ID
			seenPosts[key] = p
		}
		for _, p := range posts90 {
			key := p.Platform + ":" + p.ID
			if _, exists := seenPosts[key]; !exists {
				seenPosts[key] = p
			}
		}

		demo := normalizeDemographics(acctIn.Demographics, acctIn.FollowersCount)

		summary := MediaKitAccountSummary{
			AccountID:            acctIn.Account.AccountID,
			Username:             acctIn.Account.Handle,
			Platform:             acctIn.Account.Platform,
			FollowersCount:       acctIn.FollowersCount,
			MediaCount:           acctIn.MediaCount,
			Demographics:         demo,
			Stats30d:             computeFormatBreakdown(posts30),
			Stats90d:             computeFormatBreakdown(posts90),
			AvgEngagementRate30d: computeOverallEngagementRate(posts30),
			AvgEngagementRate90d: computeOverallEngagementRate(posts90),
		}
		kit.Accounts = append(kit.Accounts, summary)
	}

	allPosts := make([]MediaMetric, 0, len(seenPosts))
	for _, p := range seenPosts {
		allPosts = append(allPosts, p)
	}
	top, _ := rankPosts(allPosts, mediaKitTopPosts)
	kit.TopPosts = top

	if in.IncludeMarkdown {
		kit.Markdown = renderMediaKitMarkdown(kit)
	}
	return kit
}

func normalizePlatformPosts(posts []MediaMetric, platform string) []MediaMetric {
	if len(posts) == 0 {
		return nil
	}
	out := make([]MediaMetric, len(posts))
	for i, p := range posts {
		if p.Platform == "" {
			p.Platform = platform
		}
		out[i] = p
	}
	return out
}

func computeOverallEngagementRate(posts []MediaMetric) float64 {
	totalViews := 0
	totalInteractions := 0
	for _, p := range posts {
		totalViews += p.EffectiveReachOrViews()
		totalInteractions += p.EffectiveInteractions()
	}
	return safeRate(totalInteractions, totalViews)
}

func normalizeDemographics(raw *Demographics, followersCount int) *Demographics {
	out := &Demographics{}
	if raw != nil {
		out.Age = topDemographicBuckets(raw.Age, mediaKitTopDemographics)
		out.Gender = topDemographicBuckets(raw.Gender, mediaKitTopDemographics)
		out.Country = topDemographicBuckets(raw.Country, mediaKitTopDemographics)
		out.City = topDemographicBuckets(raw.City, mediaKitTopDemographics)
		out.PrivacyFloorNote = strings.TrimSpace(raw.PrivacyFloorNote)
	}

	hasData := len(out.Age) > 0 || len(out.Gender) > 0 || len(out.Country) > 0 || len(out.City) > 0
	if !hasData && followersCount < DemographicsMinFollowers && out.PrivacyFloorNote == "" {
		out.PrivacyFloorNote = privacyFloorNoteText
	}
	if !hasData && out.PrivacyFloorNote == "" {
		return nil
	}
	return out
}

func topDemographicBuckets(in []DemographicBucket, limit int) []DemographicBucket {
	if len(in) == 0 {
		return nil
	}
	total := 0
	clean := make([]DemographicBucket, 0, len(in))
	for _, b := range in {
		if b.Value <= 0 {
			continue
		}
		total += b.Value
		clean = append(clean, DemographicBucket{
			Key:      SanitizeMarkdownText(b.Key, 48),
			Value:    b.Value,
			SharePct: b.SharePct,
		})
	}
	if len(clean) == 0 {
		return nil
	}

	sort.Slice(clean, func(i, j int) bool {
		if clean[i].Value != clean[j].Value {
			return clean[i].Value > clean[j].Value
		}
		return clean[i].Key < clean[j].Key
	})

	if len(clean) > limit {
		clean = clean[:limit]
	}
	for i := range clean {
		if clean[i].SharePct <= 0 && total > 0 {
			clean[i].SharePct = round4((float64(clean[i].Value) / float64(total)) * 100.0)
		}
	}
	return clean
}

func renderMediaKitMarkdown(kit MediaKit) string {
	var b strings.Builder

	title := "Creator Media Kit"
	if kit.CreatorName != "" {
		title = fmt.Sprintf("Creator Media Kit — %s", kit.CreatorName)
	}
	_, _ = fmt.Fprintf(&b, "# %s\n\n", title)
	if kit.GeneratedAt != "" {
		_, _ = fmt.Fprintf(&b, "_Generated: %s_\n\n", kit.GeneratedAt)
	}
	_, _ = fmt.Fprintf(&b, "**Combined Reach:** %d total followers across %d account(s) (%d total posts)\n\n",
		kit.TotalFollowers, len(kit.Accounts), kit.TotalMediaCount)

	if len(kit.Accounts) > 0 {
		b.WriteString("## Connected Accounts\n\n")
		b.WriteString("| Platform | Handle | Followers | Media Count | 30d Avg Eng. | 90d Avg Eng. |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | ---: |\n")
		for _, a := range kit.Accounts {
			_, _ = fmt.Fprintf(&b, "| %s | @%s | %d | %d | %.2f%% | %.2f%% |\n",
				SanitizeTableCell(a.Platform, 24),
				SanitizeTableCell(a.Username, 48),
				a.FollowersCount,
				a.MediaCount,
				a.AvgEngagementRate30d*100,
				a.AvgEngagementRate90d*100,
			)
		}
	}

	for _, a := range kit.Accounts {
		_, _ = fmt.Fprintf(&b, "\n## @%s (%s)\n", SanitizeMarkdownText(a.Username, 48), SanitizeMarkdownText(a.Platform, 24))
		if a.Demographics != nil {
			b.WriteString("\n### Audience Demographics (Top 3)\n")
			if a.Demographics.PrivacyFloorNote != "" {
				_, _ = fmt.Fprintf(&b, "- %s\n", a.Demographics.PrivacyFloorNote)
			}
			writeDemoLine(&b, "Age", a.Demographics.Age)
			writeDemoLine(&b, "Gender", a.Demographics.Gender)
			writeDemoLine(&b, "Country", a.Demographics.Country)
			writeDemoLine(&b, "City", a.Demographics.City)
		}
		if len(a.Stats30d) > 0 {
			b.WriteString("\n### 30-Day Performance by Format\n\n")
			writeFormatTable(&b, a.Stats30d)
		}
		if len(a.Stats90d) > 0 {
			b.WriteString("\n### 90-Day Performance by Format\n\n")
			writeFormatTable(&b, a.Stats90d)
		}
	}

	if len(kit.TopPosts) > 0 {
		b.WriteString("\n## Top Performing Posts\n\n")
		b.WriteString("| Platform | Format | Views/Reach | Interactions | Engagement | Caption | Link |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | --- | --- |\n")
		for _, p := range kit.TopPosts {
			link := ""
			if p.Permalink != "" {
				link = fmt.Sprintf("[View](%s)", SanitizeMarkdownText(p.Permalink, 200))
			}
			_, _ = fmt.Fprintf(&b, "| %s | %s | %d | %d | %.2f%% | %s | %s |\n",
				SanitizeTableCell(p.Platform, 24),
				SanitizeTableCell(p.Format, 24),
				p.ViewsOrReach,
				p.Interactions,
				p.EngagementRate*100,
				WrapUntrustedCaption(p.Caption, DefaultCaptionMaxRunes),
				link,
			)
		}
	}

	return b.String()
}

func writeDemoLine(b *strings.Builder, label string, buckets []DemographicBucket) {
	if len(buckets) == 0 {
		return
	}
	parts := make([]string, 0, len(buckets))
	for _, bk := range buckets {
		parts = append(parts, fmt.Sprintf("%s (%.1f%%)", bk.Key, bk.SharePct))
	}
	_, _ = fmt.Fprintf(b, "- **%s:** %s\n", label, strings.Join(parts, ", "))
}

func writeFormatTable(b *strings.Builder, stats []FormatStats) {
	b.WriteString("| Format | Posts | Avg Views/Reach | Avg Interactions | Avg Engagement |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: |\n")
	for _, s := range stats {
		_, _ = fmt.Fprintf(b, "| %s | %d | %.1f | %.1f | %.2f%% |\n",
			SanitizeTableCell(s.Format, 24), s.Count, s.AvgViewsOrReach, s.AvgInteractions, s.AvgEngagementRate*100)
	}
}
