package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/meta/instagram"
	"github.com/salacoste/threads-instagram-mcp/internal/tools"
)

// IGStoriesHandlers returns the Wave-13A-1 read-only Instagram Stories handler bindings
// for Gate 13 registration (zero Meta writes).
func (s *Server) IGStoriesHandlers() map[string]Handler {
	return map[string]Handler{
		"ig_list_stories":       s.handleIGListStories,
		"ig_get_story_insights": s.handleIGGetStoryInsights,
	}
}

type igStoryItemView struct {
	ID               string              `json:"id"`
	MediaType        string              `json:"media_type"`
	MediaProductType string              `json:"media_product_type,omitempty"`
	MediaURL         string              `json:"media_url,omitempty"`
	ThumbnailURL     string              `json:"thumbnail_url,omitempty"`
	Permalink        string              `json:"permalink,omitempty"`
	Timestamp        string              `json:"timestamp,omitempty"`
	Caption          *igCaptionUntrusted `json:"caption,omitempty"`
	Shortcode        string              `json:"shortcode,omitempty"`
}

type igListStoriesOutput struct {
	Items      []igStoryItemView `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

func (s *Server) handleIGListStories(ctx context.Context, call Call) (Reply, error) {
	// Parse once without account binding to catch bad limit/format/cursor with zero Meta calls.
	prelim, err := tools.ParseIGListStoriesArgs(call.Args, "")
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_list_stories", prelim.Account)
	if err != nil {
		return nil, err
	}
	sc, ok := client.(instagram.StoriesClient)
	if !ok {
		return nil, errs.New(errs.CodeUnavailable, "instagram stories client is not available")
	}

	// Re-validate cursor against resolved account ID to reject foreign-account cursors.
	parsed, err := tools.ParseIGListStoriesArgs(call.Args, domain.AccountID(acct.ID))
	if err != nil {
		return nil, err
	}

	page, err := sc.ListStories(ctx, acct.MetaUserID, parsed.Limit, parsed.Cursor)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}

	items := make([]igStoryItemView, 0, len(page.Items))
	for _, st := range page.Items {
		item := igStoryItemView{
			ID:               st.ID,
			MediaType:        st.MediaType,
			MediaProductType: st.MediaProductType,
			MediaURL:         st.MediaURL,
			ThumbnailURL:     st.ThumbnailURL,
			Permalink:        st.Permalink,
			Shortcode:        st.Shortcode,
		}
		if !st.Timestamp.IsZero() {
			item.Timestamp = st.Timestamp.UTC().Format(time.RFC3339)
		}
		if st.Caption != "" {
			item.Caption = &igCaptionUntrusted{
				Untrusted: true,
				Source:    untrustedSource,
				Notice:    untrustedNotice,
				Text:      st.Caption,
			}
		}
		items = append(items, item)
	}

	nextCursor := ""
	if page.After != "" {
		nextCursor = tools.EncodeIGCursor(domain.AccountID(acct.ID), page.After)
	}

	out := igListStoriesOutput{
		Items:      items,
		NextCursor: nextCursor,
	}

	if parsed.Format == string(FormatCompact) {
		return Result{
			Text:       formatCompactIGStories(items, nextCursor),
			Structured: out,
		}, nil
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram active stories (%d):", len(items))
	for _, it := range items {
		_, _ = fmt.Fprintf(&b, "\n- id=%s type=%s", it.ID, it.MediaType)
		if it.Timestamp != "" {
			_, _ = fmt.Fprintf(&b, " at=%s", it.Timestamp)
		}
		if it.Permalink != "" {
			_, _ = fmt.Fprintf(&b, " permalink=%s", it.Permalink)
		}
		if it.Caption != nil && it.Caption.Text != "" {
			_, _ = fmt.Fprintf(&b, " caption=%s", wrapUntrustedText(it.Caption.Text))
		}
	}
	if nextCursor != "" {
		_, _ = fmt.Fprintf(&b, "\nnext_cursor=%s", nextCursor)
	}

	return Result{
		Text:       b.String(),
		Structured: out,
	}, nil
}

func formatCompactIGStories(items []igStoryItemView, nextCursor string) string {
	var b strings.Builder
	b.WriteString("id\tat\ttype\tcaption")
	for _, it := range items {
		caption := ""
		if it.Caption != nil {
			caption = it.Caption.Text
		}
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(it.ID))
		b.WriteByte('\t')
		b.WriteString(compactTimestamp(it.Timestamp))
		b.WriteByte('\t')
		b.WriteString(compactMediaType(it.MediaType))
		b.WriteByte('\t')
		b.WriteString(compactUntrusted(caption))
	}
	appendNextCursor(&b, nextCursor)
	return b.String()
}

func (s *Server) handleIGGetStoryInsights(ctx context.Context, call Call) (Reply, error) {
	parsed, err := tools.ParseIGGetStoryInsightsArgs(call.Args)
	if err != nil {
		return nil, err
	}

	acct, client, _, err := s.resolveIGClient(ctx, "ig_get_story_insights", parsed.Account)
	if err != nil {
		return nil, err
	}
	sc, ok := client.(instagram.StoriesClient)
	if !ok {
		return nil, errs.New(errs.CodeUnavailable, "instagram stories client is not available")
	}

	res, err := sc.GetStoryInsights(ctx, parsed.StoryID, parsed.Metrics)
	if err != nil {
		return nil, s.handleIGCallError(ctx, acct, err)
	}
	if res.Values == nil {
		res.Values = []instagram.InsightMetric{}
	}

	if parsed.Format == string(FormatCompact) {
		return Result{
			Text:       formatCompactIGStoryInsights(res),
			Structured: res,
		}, nil
	}

	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "Instagram story insights for %s (%d metrics):", res.StoryID, len(res.Values))
	for _, m := range res.Values {
		switch {
		case m.Value != nil && len(m.BreakdownValues) > 0:
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d (%d breakdown buckets)", m.Metric, m.Period, *m.Value, len(m.BreakdownValues))
		case m.Value != nil:
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d", m.Metric, m.Period, *m.Value)
		case len(m.BreakdownValues) > 0:
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): %d breakdown buckets", m.Metric, m.Period, len(m.BreakdownValues))
		default:
			_, _ = fmt.Fprintf(&b, "\n- %s (%s): 0", m.Metric, m.Period)
		}
	}
	for _, w := range res.Warnings {
		_, _ = fmt.Fprintf(&b, "\nwarning[%s]: %s", w.Code, w.Message)
	}

	return Result{
		Text:       b.String(),
		Structured: res,
	}, nil
}

func formatCompactIGStoryInsights(res instagram.StoryInsightsResult) string {
	var b strings.Builder
	b.WriteString("metric\tperiod\tvalue\tbreakdowns")
	for _, m := range res.Values {
		val := ""
		if m.Value != nil {
			val = strconv.Itoa(*m.Value)
		}
		bds := make([]string, 0, len(m.BreakdownValues))
		for _, bv := range m.BreakdownValues {
			key := collapseSingleLine(bv.Key)
			if key == "" {
				key = collapseSingleLine(bv.Dimension)
			}
			bds = append(bds, key+"="+strconv.Itoa(bv.Value))
		}
		b.WriteByte('\n')
		b.WriteString(collapseSingleLine(m.Metric))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(m.Period))
		b.WriteByte('\t')
		b.WriteString(val)
		b.WriteByte('\t')
		b.WriteString(strings.Join(bds, ","))
	}
	for _, w := range res.Warnings {
		b.WriteString("\nwarning\t")
		b.WriteString(collapseSingleLine(w.Code))
		b.WriteByte('\t')
		b.WriteString(collapseSingleLine(w.Message))
	}
	return b.String()
}
