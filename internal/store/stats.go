package store

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"
)

// MaxStatsWeeks bounds the Stats reporting window.
const MaxStatsWeeks = 52

const oldestOpenCount = 5

// Stats summarizes the issues of a project, or across all projects.
type Stats struct {
	Weeks      []WeekStats  `json:"weeks"`
	Open       int          `json:"open"`
	InProgress int          `json:"in_progress"`
	Review     int          `json:"review"`
	LeadTime   Durations    `json:"lead_time"`
	CycleTime  Durations    `json:"cycle_time"`
	OldestOpen []StatsIssue `json:"oldest_open"`
}

// WeekStats counts issues created and finished during the week starting at Start
// (Monday 00:00 UTC).
type WeekStats struct {
	Start  time.Time `json:"start"`
	Opened int       `json:"opened"`
	Done   int       `json:"done"`
	Closed int       `json:"closed"`
}

// Durations summarizes completion times for issues marked done within the window.
type Durations struct {
	Count         int     `json:"count"`
	MedianSeconds float64 `json:"median_seconds"`
	P90Seconds    float64 `json:"p90_seconds"`
}

// StatsIssue is a compact issue summary listed in Stats.OldestOpen.
type StatsIssue struct {
	Ref       string    `json:"ref"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

// Stats summarizes a project's issues (or every project's when projectKey is
// empty), optionally filtered to issues carrying label, over the last weeks weeks.
func (s *Store) Stats(ctx context.Context, projectKey, label string, weeks int) (*Stats, error) {
	if weeks < 1 || weeks > MaxStatsWeeks {
		return nil, fmt.Errorf("%w: weeks must be 1 to %d", ErrInvalid, MaxStatsWeeks)
	}
	issues, err := s.ListIssues(ctx, projectKey, IssueFilter{Label: label})
	if err != nil {
		return nil, err
	}

	firstWeek := weekStart(s.now()).AddDate(0, 0, -7*(weeks-1))
	st := &Stats{
		Weeks:      make([]WeekStats, weeks),
		OldestOpen: []StatsIssue{},
	}
	for i := range st.Weeks {
		st.Weeks[i].Start = firstWeek.AddDate(0, 0, 7*i)
	}

	weekIndex := func(t time.Time) int {
		if t.Before(firstWeek) {
			return -1
		}
		if idx := int(t.Sub(firstWeek) / (7 * 24 * time.Hour)); idx < weeks {
			return idx
		}
		return -1
	}

	var lead, cycle []time.Duration
	var active []*Issue
	for _, is := range issues {
		if w := weekIndex(is.CreatedAt); w >= 0 {
			st.Weeks[w].Opened++
		}
		switch is.Status {
		case "open":
			st.Open++
		case "in_progress":
			st.InProgress++
		case "review":
			st.Review++
		}
		if slices.Contains(ActiveStatuses, is.Status) {
			active = append(active, is)
		}
		if is.FinishedAt == nil {
			continue
		}
		w := weekIndex(*is.FinishedAt)
		if w < 0 {
			continue
		}
		if is.Status == statusClosed {
			st.Weeks[w].Closed++
			continue
		}
		st.Weeks[w].Done++
		lead = append(lead, is.FinishedAt.Sub(is.CreatedAt))
		if is.StartedAt != nil {
			cycle = append(cycle, is.FinishedAt.Sub(*is.StartedAt))
		}
	}

	st.LeadTime = summarizeDurations(lead)
	st.CycleTime = summarizeDurations(cycle)

	sort.SliceStable(active, func(i, j int) bool {
		return active[i].CreatedAt.Before(active[j].CreatedAt)
	})
	for _, is := range active[:min(len(active), oldestOpenCount)] {
		st.OldestOpen = append(st.OldestOpen, StatsIssue{
			Ref:       is.Ref,
			Title:     is.Title,
			Status:    is.Status,
			CreatedAt: is.CreatedAt,
		})
	}
	return st, nil
}

func weekStart(t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
}

func summarizeDurations(ds []time.Duration) Durations {
	if len(ds) == 0 {
		return Durations{}
	}
	slices.Sort(ds)
	percentile := func(p float64) time.Duration {
		idx := max(0, int(math.Ceil(p*float64(len(ds))))-1)
		return ds[idx]
	}
	return Durations{
		Count:         len(ds),
		MedianSeconds: percentile(0.5).Seconds(),
		P90Seconds:    percentile(0.9).Seconds(),
	}
}
