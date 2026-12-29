package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// ConfidenceLow is assigned to best-time slots with fewer than 10 historical posts.
	ConfidenceLow = "low"
	// ConfidenceMedium is assigned to best-time slots with 10..29 historical posts.
	ConfidenceMedium = "medium"
	// ConfidenceHigh is assigned to best-time slots with 30 or more historical posts.
	ConfidenceHigh = "high"

	engagementBlendWeight = 0.7
	onlineBlendWeight     = 0.3
)

// BestTimeInput supplies historical posts, optional Instagram online_followers hourly counts,
// and target IANA timezone for ComputeBestTimes.
type BestTimeInput struct {
	Posts           []MediaMetric
	Timezone        string
	OnlineFollowers map[int]int // optional hour (0..23) -> online follower count
	TopN            int         // default 5
}

// BestTimeSlot is one recommended (weekday, hour) publishing slot in the requested timezone.
type BestTimeSlot struct {
	Weekday              string  `json:"weekday"`
	WeekdayNum           int     `json:"weekday_num"`
	Hour                 int     `json:"hour"`
	Score                float64 `json:"score"`
	AvgEngagementRate    float64 `json:"avg_engagement_rate"`
	OnlineFollowersScore float64 `json:"online_followers_score,omitempty"`
	SampleSize           int     `json:"sample_size"`
	Confidence           string  `json:"confidence"`
}

// BestTimeReport is the deterministic output of ComputeBestTimes.
type BestTimeReport struct {
	Timezone            string         `json:"timezone"`
	TotalPostsAnalyzed  int            `json:"total_posts_analyzed"`
	UsedOnlineFollowers bool           `json:"used_online_followers"`
	Slots               []BestTimeSlot `json:"slots"`
	Note                string         `json:"note,omitempty"`
}

// ComputeBestTimes aggregates historical post engagement by (weekday, hour) in the requested
// IANA timezone, optionally blends Instagram online_followers hourly audience activity,
// and returns the top recommended slots sorted by composite score.
func ComputeBestTimes(in BestTimeInput) (BestTimeReport, error) {
	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return BestTimeReport{}, errs.InvalidArgument("timezone", fmt.Sprintf("invalid IANA timezone %q: %v", tz, err))
	}

	topN := in.TopN
	if topN <= 0 {
		topN = DefaultTopN
	}
	if topN > MaxTopN {
		topN = MaxTopN
	}

	type slotKey struct {
		weekday time.Weekday
		hour    int
	}
	type slotAcc struct {
		count   int
		rateSum float64
	}

	buckets := make(map[slotKey]*slotAcc)
	analyzed := 0
	for _, p := range in.Posts {
		if p.Timestamp.IsZero() {
			continue
		}
		local := p.Timestamp.In(loc)
		k := slotKey{
			weekday: local.Weekday(),
			hour:    local.Hour(),
		}
		a := buckets[k]
		if a == nil {
			a = &slotAcc{}
			buckets[k] = a
		}
		a.count++
		a.rateSum += p.EngagementRate()
		analyzed++
	}

	// Normalize optional online_followers hourly map to [0, 1].
	maxOnline := 0
	for h, v := range in.OnlineFollowers {
		if h >= 0 && h <= 23 && v > maxOnline {
			maxOnline = v
		}
	}
	useOnline := maxOnline > 0

	report := BestTimeReport{
		Timezone:            tz,
		TotalPostsAnalyzed:  analyzed,
		UsedOnlineFollowers: useOnline,
		Slots:               []BestTimeSlot{},
	}

	if len(buckets) == 0 {
		if !useOnline {
			report.Note = "No timestamped historical posts available to compute best publishing times."
			return report, nil
		}
		// Fall back to hourly online_followers peaks when no historical posts exist yet.
		type hourScore struct {
			hour  int
			score float64
		}
		hours := make([]hourScore, 0, len(in.OnlineFollowers))
		for h, v := range in.OnlineFollowers {
			if h < 0 || h > 23 || v <= 0 {
				continue
			}
			hours = append(hours, hourScore{hour: h, score: round6(float64(v) / float64(maxOnline))})
		}
		sort.Slice(hours, func(i, j int) bool {
			if hours[i].score != hours[j].score {
				return hours[i].score > hours[j].score
			}
			return hours[i].hour < hours[j].hour
		})
		if len(hours) > topN {
			hours = hours[:topN]
		}
		for _, hs := range hours {
			report.Slots = append(report.Slots, BestTimeSlot{
				Weekday:              "Any",
				WeekdayNum:           -1,
				Hour:                 hs.hour,
				Score:                hs.score,
				OnlineFollowersScore: hs.score,
				SampleSize:           0,
				Confidence:           ConfidenceLow,
			})
		}
		report.Note = "Recommendations based solely on online_followers because no historical posts were found."
		return report, nil
	}

	// Compute max average engagement rate across populated slots for [0, 1] normalization.
	maxAvgRate := 0.0
	avgRates := make(map[slotKey]float64, len(buckets))
	for k, a := range buckets {
		avg := a.rateSum / float64(a.count)
		avgRates[k] = avg
		if avg > maxAvgRate {
			maxAvgRate = avg
		}
	}

	slots := make([]BestTimeSlot, 0, len(buckets))
	for k, a := range buckets {
		avgRate := avgRates[k]
		normEng := 0.0
		if maxAvgRate > 0 {
			normEng = avgRate / maxAvgRate
		}

		var (
			score       float64
			onlineScore float64
		)
		if useOnline {
			onlineScore = float64(in.OnlineFollowers[k.hour]) / float64(maxOnline)
			score = engagementBlendWeight*normEng + onlineBlendWeight*onlineScore
		} else {
			score = normEng
		}

		slots = append(slots, BestTimeSlot{
			Weekday:              k.weekday.String(),
			WeekdayNum:           int(k.weekday),
			Hour:                 k.hour,
			Score:                round6(score),
			AvgEngagementRate:    round6(avgRate),
			OnlineFollowersScore: round6(onlineScore),
			SampleSize:           a.count,
			Confidence:           confidenceForSampleSize(a.count),
		})
	}

	sort.Slice(slots, func(i, j int) bool {
		if slots[i].Score != slots[j].Score {
			return slots[i].Score > slots[j].Score
		}
		if slots[i].SampleSize != slots[j].SampleSize {
			return slots[i].SampleSize > slots[j].SampleSize
		}
		if slots[i].WeekdayNum != slots[j].WeekdayNum {
			return slots[i].WeekdayNum < slots[j].WeekdayNum
		}
		return slots[i].Hour < slots[j].Hour
	})

	if len(slots) > topN {
		slots = slots[:topN]
	}
	report.Slots = slots
	return report, nil
}

func confidenceForSampleSize(n int) string {
	switch {
	case n >= 30:
		return ConfidenceHigh
	case n >= 10:
		return ConfidenceMedium
	default:
		return ConfidenceLow
	}
}
