package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIssueStartedFinished(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	t0 := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	s.now = func() time.Time { return at(0) }
	mustIssue(t, s, "AA", "t", "", nil)

	set := func(h int, st string) *Issue {
		t.Helper()
		s.now = func() time.Time { return at(h) }
		is, err := s.UpdateIssue(ctx, "AA-1", IssuePatch{Status: ptr(st)})
		if err != nil {
			t.Fatal(err)
		}
		return is
	}
	check := func(step string, is *Issue, started, finished int) {
		t.Helper()
		if got := is.StartedAt; (started < 0) != (got == nil) || got != nil && !got.Equal(at(started)) {
			t.Errorf("%s: started_at = %v, want hour %d", step, got, started)
		}
		if got := is.FinishedAt; (finished < 0) != (got == nil) || got != nil && !got.Equal(at(finished)) {
			t.Errorf("%s: finished_at = %v, want hour %d", step, got, finished)
		}
	}

	check("start", set(1, "in_progress"), 1, -1)
	check("done", set(2, "done"), 1, 2)
	check("done to closed keeps the finish", set(3, "closed"), 1, 2)
	s.now = func() time.Time { return at(4) }
	if _, err := s.AddComment(ctx, "AA-1", "a", "late note"); err != nil {
		t.Fatal(err)
	}
	is, err := s.GetIssue(ctx, "AA-1")
	if err != nil {
		t.Fatal(err)
	}
	check("comment", is, 1, 2)
	check("reopen", set(5, "open"), 1, -1)
	check("restart keeps the first start", set(6, "in_progress"), 1, -1)
	check("done again", set(7, "done"), 1, 7)
}

func TestMigrateV4(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatal(err)
	}
	qs := append([]string{}, migrations[:4]...)
	qs = append(qs,
		`PRAGMA user_version = 4`,
		`INSERT INTO projects (id, key, name, created_at) VALUES (1, 'ET', 'Tracker', '2026-01-01T00:00:00Z')`,
		`INSERT INTO issues (project_id, number, title, status, created_at, updated_at) VALUES
			(1, 1, 'a', 'done', '2026-01-01T00:00:00Z', '2026-01-05T00:00:00Z'),
			(1, 2, 'b', 'in_progress', '2026-01-01T00:00:00Z', '2026-01-06T00:00:00Z')`)
	for _, q := range qs {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	is, err := s.ListIssues(ctx, "ET", IssueFilter{})
	if err != nil || len(is) != 2 {
		t.Fatalf("ListIssues = %v, %v", is, err)
	}
	if f := is[0].FinishedAt; f == nil || !f.Equal(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("done issue finished_at = %v", f)
	}
	if is[1].FinishedAt != nil || is[1].StartedAt != nil {
		t.Errorf("active issue = %+v, want no timestamps", is[1])
	}
}

func TestSchemaFinishedStatuses(t *testing.T) {
	want := "status IN ('" + strings.Join(FinishedStatuses, "', '") + "')"
	if !strings.Contains(migrations[4], want) {
		t.Errorf("migration 005 lacks %q", want)
	}
}

func TestStats(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")
	mon := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	day := func(d float64) time.Time { return mon.Add(time.Duration(d * 24 * float64(time.Hour))) }
	add := func(d float64, key string, labels ...string) {
		t.Helper()
		s.now = func() time.Time { return day(d) }
		mustIssue(t, s, key, "t", "", labels)
	}
	set := func(d float64, ref, st string) {
		t.Helper()
		s.now = func() time.Time { return day(d) }
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}

	add(-10, "AA")
	add(0, "AA", "ui")
	add(1, "AA", "ui")
	add(8, "AA")
	add(9, "AA")
	add(15, "BB", "ui")
	add(9, "AA")
	set(1, "AA-2", "in_progress")
	set(2, "AA-2", "done")
	set(7, "AA-3", "done")
	set(10, "AA-4", "closed")
	set(10, "AA-5", "in_progress")
	set(15, "BB-1", "in_progress")
	set(16, "BB-1", "done")
	set(10, "AA-6", "in_progress")
	set(11, "AA-6", "review")
	s.now = func() time.Time { return day(16.5) }

	st, err := s.Stats(ctx, "", "", 3)
	if err != nil {
		t.Fatal(err)
	}
	type wk struct{ opened, done, closed int }
	want := []wk{{2, 1, 0}, {3, 1, 1}, {1, 1, 0}}
	for i, w := range st.Weeks {
		if got := (wk{w.Opened, w.Done, w.Closed}); got != want[i] || !w.Start.Equal(day(float64(7*i))) {
			t.Errorf("week %d = %v %+v, want %v %+v", i, w.Start, got, day(float64(7*i)), want[i])
		}
	}
	if st.Open != 1 || st.InProgress != 1 || st.Review != 1 {
		t.Errorf("open, in progress, review = %d, %d, %d; want 1, 1, 1", st.Open, st.InProgress, st.Review)
	}
	const d = 24 * 3600
	if got := st.LeadTime; got != (Durations{Count: 3, MedianSeconds: 2 * d, P90Seconds: 6 * d}) {
		t.Errorf("lead time = %+v", got)
	}
	if got := st.CycleTime; got != (Durations{Count: 2, MedianSeconds: 1 * d, P90Seconds: 1 * d}) {
		t.Errorf("cycle time = %+v", got)
	}
	if len(st.OldestOpen) != 3 || st.OldestOpen[0].Ref != "AA-1" || st.OldestOpen[1].Ref != "AA-5" || st.OldestOpen[2].Ref != "AA-6" {
		t.Errorf("oldest open = %+v", st.OldestOpen)
	}

	st, err = s.Stats(ctx, "aa", "ui", 3)
	if err != nil {
		t.Fatal(err)
	}
	if st.LeadTime.Count != 2 || st.Weeks[0].Opened != 2 || st.Weeks[2].Opened != 0 || st.Open != 0 {
		t.Errorf("AA, ui = %+v", st)
	}
	if _, err := s.Stats(ctx, "ZZ", "", 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: got %v", err)
	}
	for _, w := range []int{0, MaxStatsWeeks + 1} {
		if _, err := s.Stats(ctx, "", "", w); !errors.Is(err, ErrInvalid) {
			t.Errorf("weeks %d: got %v", w, err)
		}
	}
	if st, err := s.Stats(ctx, "", "", 1); err != nil || len(st.Weeks) != 1 || st.LeadTime.Count != 1 {
		t.Errorf("one week = %+v, %v", st, err)
	}
}
