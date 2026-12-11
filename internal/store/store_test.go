package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "tracker.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func mustProject(t *testing.T, s *Store, key string) {
	t.Helper()
	if _, err := s.CreateProject(context.Background(), Project{Key: key}); err != nil {
		t.Fatal(err)
	}
}

func mustIssue(t *testing.T, s *Store, key, title, body string, labels []string) *Issue {
	t.Helper()
	is, err := s.CreateIssueWith(context.Background(), key, NewIssue{
		Title:  title,
		Body:   body,
		Labels: labels,
	})
	if err != nil {
		t.Fatal(err)
	}
	return is
}

func checkValues(t *testing.T, schema, col string) []string {
	t.Helper()
	m := regexp.MustCompile(`CHECK \(` + col + ` IN \(([^)]*)\)\)`).FindStringSubmatch(schema)
	if m == nil {
		t.Fatalf("CHECK (%s IN ...) not found in schema", col)
	}
	var got []string
	for _, q := range regexp.MustCompile(`'([^']*)'`).FindAllStringSubmatch(m[1], -1) {
		got = append(got, q[1])
	}
	return got
}

func ptr[T any](v T) *T { return &v }

func TestDefaultPath(t *testing.T) {
	if got, want := PathIn("/data"), filepath.Join("/data", "embedded-tracker", "tracker.db"); got != want {
		t.Errorf("PathIn = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "/xdg")
	if got, want := DefaultPath(), PathIn("/xdg"); got != want {
		t.Errorf("DefaultPath with XDG_DATA_HOME = %q, want %q", got, want)
	}
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", "/home/u")
	if got, want := DefaultPath(), PathIn(filepath.Join("/home/u", ".local", "share")); got != want {
		t.Errorf("DefaultPath without XDG_DATA_HOME = %q, want %q", got, want)
	}
}

func TestProjects(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)

	p, err := s.CreateProject(ctx, Project{Key: "et", Name: "Embedded Tracker"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Key != "ET" {
		t.Errorf("key = %q, want upper-cased ET", p.Key)
	}
	if _, err := s.CreateProject(ctx, Project{Key: "ET"}); !errors.Is(err, ErrConflict) {
		t.Errorf("duplicate key: got %v, want ErrConflict", err)
	}
	for _, bad := range []string{"", "E", "1AB", "A-B", "ABCDEFGHIJK"} {
		if _, err := s.CreateProject(ctx, Project{Key: bad}); !errors.Is(err, ErrInvalid) {
			t.Errorf("key %q: got %v, want ErrInvalid", bad, err)
		}
	}
	if _, err := s.GetProject(ctx, "NOPE"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project: got %v, want ErrNotFound", err)
	}

	p, err = s.UpdateProject(ctx, "et", ProjectPatch{Description: ptr("desc")})
	if err != nil || p.Description != "desc" || p.Name != "Embedded Tracker" {
		t.Errorf("update: %+v, %v", p, err)
	}
	if _, err := s.UpdateProject(ctx, "ET", ProjectPatch{Name: ptr("   ")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty name update: got %v, want ErrInvalid", err)
	}
	if _, err := s.UpdateProject(ctx, "NOPE", ProjectPatch{Description: ptr("d")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing project: got %v, want ErrNotFound", err)
	}

	mustIssue(t, s, "ET", "x", "", nil)
	if err := s.DeleteProject(ctx, "ET", false); !errors.Is(err, ErrConflict) {
		t.Errorf("delete non-empty: got %v, want ErrConflict", err)
	}
	mustProject(t, s, "EMPTY")
	if err := s.DeleteProject(ctx, "EMPTY", false); err != nil {
		t.Errorf("delete empty: %v", err)
	}
	// Migration 007 seeds EPIC.
	if ps, err := s.ListProjects(ctx); err != nil || len(ps) != 2 || ps[0].Key != "EPIC" || ps[1].Key != "ET" {
		t.Errorf("ListProjects = %d, %v, want EPIC and ET", len(ps), err)
	}
}

func TestDeleteProjectForce(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")
	mustIssue(t, s, "AA", "x", "", []string{"ui"})
	mustIssue(t, s, "BB", "y", "", []string{"ui"})
	if _, err := s.AddComment(ctx, "AA-1", "alice", "note"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateADR(ctx, "AA", "decision", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, "aa", true); err != nil {
		t.Fatalf("force delete: %v", err)
	}
	if _, err := s.GetProject(ctx, "AA"); !errors.Is(err, ErrNotFound) {
		t.Errorf("project after force delete: got %v, want ErrNotFound", err)
	}
	for table, want := range map[string]int{"issues": 1, "comments": 0, "issue_labels": 1, "adrs": 0} {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != want {
			t.Errorf("%s: %d rows, %v; want %d", table, n, err, want)
		}
	}
	if err := s.DeleteProject(ctx, "AA", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("force delete missing: got %v, want ErrNotFound", err)
	}
}

func TestUpdateProjectConcurrent(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if _, err := s.CreateProject(ctx, Project{Key: "ET"}); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if _, err := s.UpdateProject(ctx, "ET", ProjectPatch{Description: ptr(""), Notes: ptr("")}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for _, patch := range []ProjectPatch{{Description: ptr("d")}, {Notes: ptr("n")}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.UpdateProject(ctx, "ET", patch); err != nil {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if p, err := s.GetProject(ctx, "ET"); err != nil || p.Description != "d" || p.Notes != "n" {
			t.Fatalf("round %d: %+v, %v, want both patches applied", i, p, err)
		}
	}
}

func TestProjectDocModes(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)

	p, err := s.CreateProject(ctx, Project{Key: "ET"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Glossary != "" || p.ADRs != "" || p.Notes != "" {
		t.Errorf("new project: %+v, want modes and notes unset", p)
	}
	p, err = s.UpdateProject(ctx, "ET", ProjectPatch{Glossary: ptr("repo"), ADRs: ptr("et"), Notes: ptr("use tabs")})
	if err != nil || p.Glossary != "repo" || p.ADRs != "et" || p.Notes != "use tabs" {
		t.Fatalf("set: %+v, %v", p, err)
	}
	if p, err = s.GetProject(ctx, "ET"); err != nil || p.Glossary != "repo" || p.ADRs != "et" || p.Notes != "use tabs" {
		t.Errorf("get after set: %+v, %v", p, err)
	}
	if p, err = s.UpdateProject(ctx, "ET", ProjectPatch{ADRs: ptr("off")}); err != nil || p.Glossary != "repo" || p.ADRs != "off" || p.Notes != "use tabs" {
		t.Errorf("set adrs only: %+v, %v", p, err)
	}
	for _, patch := range []ProjectPatch{{Glossary: ptr("et")}, {ADRs: ptr("yes")}, {Glossary: ptr("REPO")}} {
		if _, err := s.UpdateProject(ctx, "ET", patch); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid patch %+v: got %v, want ErrInvalid", patch, err)
		}
	}
	if _, err := s.CreateProject(ctx, Project{Key: "OPS", ADRs: "wiki"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("create with bad mode: got %v, want ErrInvalid", err)
	}
	p, err = s.UpdateProject(ctx, "ET", ProjectPatch{Glossary: ptr(""), ADRs: ptr(""), Notes: ptr("")})
	if err != nil || p.Glossary != "" || p.ADRs != "" || p.Notes != "" {
		t.Errorf("clear: %+v, %v", p, err)
	}
	ps, err := s.ListProjects(ctx)
	if err != nil || len(ps) != 2 || ps[1].Key != "ET" || ps[1].Glossary != "" {
		t.Errorf("list: %v, %v", ps, err)
	}
	if _, err := s.db.Exec(`UPDATE projects SET adrs = 'wiki'`); err == nil {
		t.Error("schema accepted adrs = 'wiki'")
	}
}

func TestMigrateV1(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		migrations[0],
		`PRAGMA user_version = 1`,
		`INSERT INTO projects (key, name, description, created_at) VALUES ('ET', 'Tracker', 'd', '2026-01-02T03:04:05Z')`,
	} {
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

	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Errorf("user_version = %d (%v), want %d", version, err, len(migrations))
	}
	p, err := s.GetProject(ctx, "ET")
	if err != nil || p.Name != "Tracker" || p.Description != "d" || p.Glossary != "" || p.ADRs != "" || p.Notes != "" {
		t.Fatalf("migrated project: %+v, %v", p, err)
	}
	if _, err := s.UpdateProject(ctx, "ET", ProjectPatch{Glossary: ptr("off")}); err != nil {
		t.Errorf("set after migration: %v", err)
	}
	if a, err := s.CreateADR(ctx, "ET", "First decision", "", ""); err != nil || a.Ref != "ET-ADR-1" {
		t.Errorf("ADR after migration: %+v, %v", a, err)
	}
	if is, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "Labelled", Labels: []string{"ui"}}); err != nil || !slices.Equal(is.Labels, []string{"ui"}) {
		t.Errorf("labelled issue after migration: %+v, %v", is, err)
	}
}

func TestIssueLabels(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "ET")
	mustProject(t, s, "AB")

	is, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "Login", Labels: []string{"Auth", "ui", "auth"}})
	if err != nil || !slices.Equal(is.Labels, []string{"auth", "ui"}) {
		t.Fatalf("create: %+v, %v", is, err)
	}
	if is := mustIssue(t, s, "ET", "Plain", "", nil); is.Labels == nil || len(is.Labels) != 0 {
		t.Errorf("no labels: %#v, want empty, not nil", is.Labels)
	}
	mustIssue(t, s, "AB", "Elsewhere", "", []string{"infra", "ui"})
	for _, bad := range []string{"", "-x", "a,b", "has space", strings.Repeat("x", 41)} {
		if _, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "t", Labels: []string{bad}}); !errors.Is(err, ErrInvalid) {
			t.Errorf("label %q: got %v", bad, err)
		}
	}

	if got, _ := s.GetIssue(ctx, "ET-1"); !slices.Equal(got.Labels, []string{"auth", "ui"}) {
		t.Errorf("get: %v", got.Labels)
	}
	got, _ := s.ListIssues(ctx, "ET", IssueFilter{Label: "AUTH"})
	if len(got) != 1 || got[0].Ref != "ET-1" || !slices.Equal(got[0].Labels, []string{"auth", "ui"}) {
		t.Errorf("label filter: %+v", got)
	}
	if got, _ := s.ListIssues(ctx, "ET", IssueFilter{Label: " Auth "}); len(got) != 1 || got[0].Ref != "ET-1" {
		t.Errorf("label filter with spaces: %+v", got)
	}
	if ls, _ := s.ListLabels(ctx, "et"); !slices.Equal(ls, []string{"auth", "ui"}) {
		t.Errorf("project labels: %v", ls)
	}
	if ls, _ := s.ListLabels(ctx, ""); !slices.Equal(ls, []string{"auth", "infra", "ui"}) {
		t.Errorf("all labels: %v", ls)
	}
	if _, err := s.ListLabels(ctx, "NOPE"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: %v, want ErrNotFound", err)
	}

	is, err = s.UpdateIssue(ctx, "ET-1", IssuePatch{Labels: &[]string{"api"}})
	if err != nil || !slices.Equal(is.Labels, []string{"api"}) {
		t.Errorf("replace: %+v, %v", is, err)
	}
	is, err = s.UpdateIssue(ctx, "ET-1", IssuePatch{Labels: &[]string{}})
	if err != nil || len(is.Labels) != 0 {
		t.Errorf("clear: %+v, %v", is, err)
	}
	if _, err := s.UpdateIssue(ctx, "ET-1", IssuePatch{Labels: &[]string{"-bad"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad patch label: %v", err)
	}
	if ls, _ := s.ListLabels(ctx, "ET"); len(ls) != 0 {
		t.Errorf("labels after clear: %v", ls)
	}
	if ls, _ := s.ListLabels(ctx, ""); !slices.Equal(ls, []string{"infra", "ui"}) {
		t.Errorf("all labels after clear: %v", ls)
	}
}

func TestADRs(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "ET")
	mustProject(t, s, "AB")
	mustIssue(t, s, "ET", "An issue", "", nil)

	want := []string{"ET-ADR-1", "ET-ADR-2", "AB-ADR-1", "ET-ADR-3"}
	keys := []string{"et", "ET", "AB", "ET"}
	titles := []string{"Use SQLite", "No tokens", "Other project", "Squash merges"}
	for i, k := range keys {
		a, err := s.CreateADR(ctx, k, titles[i], "body of "+titles[i], "")
		if err != nil {
			t.Fatal(err)
		}
		if a.Ref != want[i] || a.Status != "accepted" || a.Project != strings.ToUpper(k) {
			t.Errorf("ADR %d: %+v, want ref %s, status accepted", i, a, want[i])
		}
	}
	if _, err := s.CreateADR(ctx, "ZZ", "t", "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: got %v, want ErrNotFound", err)
	}
	if _, err := s.CreateADR(ctx, "ET", " ", "", ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title: got %v, want ErrInvalid", err)
	}
	if _, err := s.CreateADR(ctx, "ET", "t", "", "proposed"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad status: got %v, want ErrInvalid", err)
	}
	if a, err := s.CreateADR(ctx, "AB", "Old", "", "deprecated"); err != nil || a.Status != "deprecated" || a.Ref != "AB-ADR-2" {
		t.Errorf("create with status: %+v, %v", a, err)
	}

	a, err := s.GetADR(ctx, "et-adr-2")
	if err != nil || a.Ref != "ET-ADR-2" || a.Title != "No tokens" || a.Body != "body of No tokens" {
		t.Errorf("get: %+v, %v", a, err)
	}
	if _, err := s.GetADR(ctx, "ET-ADR-99"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing ADR: got %v, want ErrNotFound", err)
	}
	if _, err := s.GetADR(ctx, "QQ-ADR-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project: got %v, want ErrNotFound", err)
	}
	for _, bad := range []string{"ET-1", "ET-ADR-", "ADR-1", "ET-ADR-x", "garbage"} {
		if _, err := s.GetADR(ctx, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("bad ref %q: got %v, want ErrInvalid", bad, err)
		}
	}

	later := a.UpdatedAt.Add(time.Hour)
	s.now = func() time.Time { return later }
	a, err = s.UpdateADR(ctx, "ET-ADR-2", ADRPatch{Status: ptr("superseded")})
	if err != nil || a.Status != "superseded" || a.Title != "No tokens" || !a.UpdatedAt.Equal(later) {
		t.Errorf("update status: %+v, %v", a, err)
	}
	a, err = s.UpdateADR(ctx, "ET-ADR-2", ADRPatch{Title: ptr(" IP allowlist "), Body: ptr("new body")})
	if err != nil || a.Title != "IP allowlist" || a.Body != "new body" || a.Status != "superseded" {
		t.Errorf("update title/body: %+v, %v", a, err)
	}
	if a, _ := s.GetADR(ctx, "ET-ADR-2"); a.Title != "IP allowlist" || a.Status != "superseded" {
		t.Errorf("get after update: %+v", a)
	}
	for _, patch := range []ADRPatch{{Status: ptr("bogus")}, {Title: ptr("  ")}} {
		if _, err := s.UpdateADR(ctx, "ET-ADR-1", patch); !errors.Is(err, ErrInvalid) {
			t.Errorf("invalid patch %+v: got %v, want ErrInvalid", patch, err)
		}
	}
	if _, err := s.UpdateADR(ctx, "ET-ADR-99", ADRPatch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update missing: got %v, want ErrNotFound", err)
	}

	refs := func(as []*ADR) []string {
		var out []string
		for _, a := range as {
			out = append(out, a.Ref)
		}
		return out
	}
	for name, tc := range map[string]struct {
		f    ADRFilter
		want []string
	}{
		"all":          {ADRFilter{}, []string{"ET-ADR-1", "ET-ADR-2", "ET-ADR-3"}},
		"accepted":     {ADRFilter{Statuses: ActiveADRStatuses}, []string{"ET-ADR-1", "ET-ADR-3"}},
		"two statuses": {ADRFilter{Statuses: []string{"superseded", "deprecated"}}, []string{"ET-ADR-2"}},
		"query title":  {ADRFilter{Query: "sqlite"}, []string{"ET-ADR-1"}},
		"query body":   {ADRFilter{Query: "new body"}, []string{"ET-ADR-2"}},
		"query+status": {ADRFilter{Query: "body of", Statuses: []string{"accepted"}}, []string{"ET-ADR-1", "ET-ADR-3"}},
		"literal %":    {ADRFilter{Query: "%"}, nil},
	} {
		got, err := s.ListADRs(ctx, "et", tc.f)
		if err != nil || !slices.Equal(refs(got), tc.want) {
			t.Errorf("%s: %v, %v, want %v", name, refs(got), err, tc.want)
		}
	}
	if _, err := s.ListADRs(ctx, "ET", ADRFilter{Statuses: []string{"open"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("list bad status: got %v, want ErrInvalid", err)
	}
	if _, err := s.ListADRs(ctx, "NOPE", ADRFilter{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("list missing project: got %v, want ErrNotFound", err)
	}

	if err := s.DeleteProject(ctx, "AB", false); !errors.Is(err, ErrConflict) {
		t.Errorf("delete project with ADRs: got %v, want ErrConflict", err)
	}
	if _, err := s.db.Exec(`UPDATE adrs SET status = 'proposed'`); err == nil {
		t.Error("schema accepted ADR status 'proposed'")
	}
	if _, err := s.db.Exec(`UPDATE adrs SET updated_at = 'garbage' WHERE number = 1`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetADR(ctx, "ET-ADR-1"); err == nil {
		t.Error("GetADR: want timestamp error")
	}
	if _, err := s.ListADRs(ctx, "ET", ADRFilter{}); err == nil {
		t.Error("ListADRs: want timestamp error")
	}
}

func TestSchemaADRStatuses(t *testing.T) {
	if got := checkValues(t, migrations[2], "status"); !slices.Equal(got, ADRStatuses) {
		t.Errorf("schema CHECK ADR statuses = %q, ADRStatuses = %q", got, ADRStatuses)
	}
}

func TestIssueNumberingIsPerProject(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")

	want := []string{"AA-1", "AA-2", "BB-1", "AA-3"}
	keys := []string{"AA", "AA", "BB", "AA"}
	for i, k := range keys {
		is, err := s.CreateIssueWith(ctx, k, NewIssue{Title: "t"})
		if err != nil {
			t.Fatal(err)
		}
		if is.Ref != want[i] {
			t.Errorf("issue %d ref = %s, want %s", i, is.Ref, want[i])
		}
	}
	if _, err := s.CreateIssueWith(ctx, "ZZ", NewIssue{Title: "t"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: got %v", err)
	}
	if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "  "}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title: got %v", err)
	}
}

func TestPruneIssues(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return start }
	for _, k := range []string{"AA", "AA", "AA", "AA", "AA", "BB"} {
		mustIssue(t, s, k, "t", "", []string{"l"})
	}
	for ref, st := range map[string]string{
		"AA-1": "done",
		"AA-2": "closed",
		"AA-4": "done",
		"AA-5": "done",
		"BB-1": "done",
	} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return start.Add(50 * 24 * time.Hour) }
	if _, err := s.AddComment(ctx, "AA-4", "a", "still relevant"); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return start.Add(100 * 24 * time.Hour) }

	refs := func(is []*Issue) []string {
		out := []string{}
		for _, i := range is {
			out = append(out, i.Ref)
		}
		return out
	}
	age := 90 * 24 * time.Hour
	if _, err := s.PruneIssues(ctx, "ZZ", age, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown project: got %v", err)
	}
	if _, err := s.PruneIssues(ctx, "", -time.Hour, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("negative age: got %v", err)
	}
	is, err := s.PruneIssues(ctx, "", age, true)
	if got, want := refs(is), []string{"AA-1", "AA-2"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("dry run = %q, %v; want %q", got, err, want)
	}
	if _, err := s.GetIssue(ctx, "AA-1"); err != nil {
		t.Errorf("dry run deleted AA-1: %v", err)
	}
	if is, err := s.PruneIssues(ctx, "BB", age, false); err != nil || len(is) != 0 {
		t.Errorf("prune BB = %q, %v; want none", refs(is), err)
	}
	is, err = s.PruneIssues(ctx, "aa", age, false)
	if got, want := refs(is), []string{"AA-1", "AA-2"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("prune = %q, %v; want %q", got, err, want)
	}
	if _, err := s.GetIssue(ctx, "AA-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("AA-1 after prune: got %v, want ErrNotFound", err)
	}
	if ls, _ := s.ListLabels(ctx, "AA"); !slices.Equal(ls, []string{"l"}) {
		t.Errorf("labels after prune = %q", ls)
	}
	if is, _ := s.ListIssues(ctx, "AA", IssueFilter{}); !slices.Equal(refs(is), []string{"AA-3", "AA-4", "AA-5"}) {
		t.Errorf("left after prune = %q", refs(is))
	}
	if is, err := s.PruneIssues(ctx, "AA", 0, false); err != nil || !slices.Equal(refs(is), []string{"AA-4"}) {
		t.Errorf("prune age 0 = %q, %v", refs(is), err)
	}
	if is := mustIssue(t, s, "AA", "t", "", nil); is.Ref != "AA-6" {
		t.Errorf("next ref after prune = %s, want AA-6", is.Ref)
	}
}

func TestIssueUpdateFilterAndComments(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "ET")
	mustIssue(t, s, "ET", "Fix login", "100% broken", nil)
	mustIssue(t, s, "ET", "Add search", "", nil)

	is, err := s.UpdateIssue(ctx, "et-1", IssuePatch{Status: ptr("in_progress")})
	if err != nil || is.Status != "in_progress" || is.Title != "Fix login" {
		t.Fatalf("update: %+v, %v", is, err)
	}
	if _, err := s.UpdateIssue(ctx, "ET-1", IssuePatch{Title: ptr("   ")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title patch: got %v", err)
	}
	if _, err := s.UpdateIssue(ctx, "ET-1", IssuePatch{Status: ptr("bogus")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad status: got %v", err)
	}
	if _, err := s.UpdateIssue(ctx, "ET-99", IssuePatch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing issue: got %v", err)
	}
	if _, err := s.GetIssue(ctx, "garbage"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad ref: got %v", err)
	}

	got, _ := s.ListIssues(ctx, "ET", IssueFilter{Statuses: []string{"open"}})
	if len(got) != 1 || got[0].Ref != "ET-2" {
		t.Errorf("status filter: %+v", got)
	}
	got, _ = s.ListIssues(ctx, "ET", IssueFilter{Query: "100%"})
	if len(got) != 1 || got[0].Ref != "ET-1" {
		t.Errorf("query filter: %+v", got)
	}
	got, _ = s.ListIssues(ctx, "ET", IssueFilter{Query: "%"})
	if len(got) != 1 || got[0].Ref != "ET-1" {
		t.Errorf("literal %% should only match ET-1, got %+v", got)
	}

	mustProject(t, s, "AB")
	mustIssue(t, s, "AB", "Other project", "", nil)
	got, _ = s.ListIssues(ctx, "", IssueFilter{Statuses: []string{"open"}})
	if len(got) != 2 || got[0].Ref != "AB-1" || got[1].Ref != "ET-2" {
		t.Errorf("all projects: %+v", got)
	}
	if _, err := s.ListIssues(ctx, "NOPE", IssueFilter{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing project: got %v", err)
	}

	if _, err := s.AddComment(ctx, "ET-1", "agent", "working on it"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment(ctx, "ET-1", "agent", " "); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty comment: got %v", err)
	}
	is, _ = s.GetIssue(ctx, "ET-1")
	if len(is.Comments) != 1 || is.Comments[0].Body != "working on it" {
		t.Errorf("comments: %+v", is.Comments)
	}
}

func TestReopenKeepsData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mustProject(t, s, "ET")
	s.Close()

	s, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s.Close()
	if _, err := s.GetProject(ctx, "ET"); err != nil {
		t.Errorf("project lost after reopen: %v", err)
	}
}

func TestOpenPathWithURISpecialChars(t *testing.T) {
	ctx := context.Background()
	for _, dir := range []string{"what?", "a#b", "100%", "sp ace", "x?y=1&z#frag"} {
		path := filepath.Join(t.TempDir(), dir, "t.db")
		s, err := Open(path)
		if err != nil {
			t.Fatalf("%q: open: %v", dir, err)
		}
		if _, err := s.CreateProject(ctx, Project{Key: "ET"}); err != nil {
			t.Fatalf("%q: create: %v", dir, err)
		}
		s.Close()
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%q: db not at expected path: %v", dir, err)
		}
		s, err = Open(path)
		if err != nil {
			t.Fatalf("%q: reopen: %v", dir, err)
		}
		if _, err := s.GetProject(ctx, "ET"); err != nil {
			t.Errorf("%q: project lost after reopen: %v", dir, err)
		}
		s.Close()
	}
}

func TestOpenRelativePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	s, err := Open(filepath.Join("sub", "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Stat(filepath.Join(dir, "sub", "t.db")); err != nil {
		t.Errorf("relative path not resolved against cwd: %v", err)
	}
}

func TestBadTimestampIsReported(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "ET")
	mustIssue(t, s, "ET", "t", "", nil)
	if _, err := s.AddComment(ctx, "ET-1", "a", "c"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE projects SET created_at = 'garbage'`,
		`UPDATE issues SET updated_at = 'garbage'`,
		`UPDATE comments SET created_at = 'garbage'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.GetProject(ctx, "ET"); err == nil {
		t.Error("GetProject: want timestamp error")
	}
	if _, err := s.ListProjects(ctx); err == nil {
		t.Error("ListProjects: want timestamp error")
	}
	if _, err := s.ListIssues(ctx, "", IssueFilter{}); err == nil {
		t.Error("ListIssues: want timestamp error")
	}
	if _, err := s.GetIssue(ctx, "ET-1"); err == nil {
		t.Error("GetIssue: want timestamp error")
	}
	if _, err := s.db.Exec(`UPDATE issues SET updated_at = created_at`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListComments(ctx, "ET-1"); err == nil {
		t.Error("ListComments: want timestamp error")
	}
}

func TestMigrate008(t *testing.T) {
	ctx := context.Background()
	const at = `'2026-01-02T03:04:05Z'`
	s := openAt(t, 7,
		`INSERT INTO projects (key, name, created_at) VALUES ('ET', 'Tracker', `+at+`)`,
		`INSERT INTO issues (id, project_id, number, title, status, agents, created_at, updated_at, started_at)
		 SELECT 10, id, 1, 'Launch', 'in_progress', 'where: x', `+at+`, `+at+`, `+at+` FROM projects WHERE key = 'EPIC'`,
		`INSERT INTO issues (id, project_id, number, title, epic_id, created_at, updated_at)
		 SELECT 11, id, 1, 'Child', 10, `+at+`, `+at+` FROM projects WHERE key = 'ET'`,
		`INSERT INTO comments (issue_id, author, body, created_at) VALUES (11, 'me', 'hi', `+at+`)`,
		`INSERT INTO issue_labels (issue_id, label) VALUES (11, 'ui')`)

	is, err := s.GetIssue(ctx, "ET-1")
	if err != nil || is.Epic != "EPIC-1" || !slices.Equal(is.Labels, []string{"ui"}) ||
		len(is.Comments) != 1 || is.Comments[0].Body != "hi" {
		t.Fatalf("ET-1 after migration: %+v, %v", is, err)
	}
	ep, err := s.GetIssue(ctx, "EPIC-1")
	if err != nil || ep.Agents != "where: x" || ep.StartedAt == nil || len(ep.Children) != 1 {
		t.Fatalf("EPIC-1 after migration: %+v, %v", ep, err)
	}
	if is, err := s.UpdateIssue(ctx, "ET-1", IssuePatch{Status: ptr("review")}); err != nil || is.Status != "review" || is.FinishedAt != nil {
		t.Errorf("set review: %+v, %v", is, err)
	}
	if ep, err := s.GetIssue(ctx, "EPIC-1"); err != nil || ep.Progress.Done != 0 || ep.Progress.Total != 1 {
		t.Errorf("review child counted as done: %+v, %v", ep, err)
	}
	if _, err := s.db.Exec(`UPDATE issues SET status = 'wat'`); err == nil {
		t.Error("schema accepted status 'wat'")
	}
	if _, err := s.db.Exec(`DELETE FROM issues WHERE id = 11`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&n); err != nil || n != 0 {
		t.Errorf("comments left after delete: %d, %v", n, err)
	}
}

func TestSchemaStatuses(t *testing.T) {
	if got := checkValues(t, migrations[7], "status"); !slices.Equal(got, Statuses) {
		t.Errorf("schema CHECK statuses = %q, Statuses = %q", got, Statuses)
	}
}

func TestSchemaModes(t *testing.T) {
	for col, modes := range map[string][]string{"glossary": GlossaryModes, "adrs": ADRModes} {
		if got, want := checkValues(t, migrations[1], col), append([]string{""}, modes...); !slices.Equal(got, want) {
			t.Errorf("schema CHECK %s = %q, want %q", col, got, want)
		}
	}
}

func TestActiveStatusesValid(t *testing.T) {
	for _, tc := range []struct {
		name        string
		active, all []string
	}{
		{"ActiveStatuses", ActiveStatuses, Statuses},
		{"FinishedStatuses", FinishedStatuses, Statuses},
		{"ActiveADRStatuses", ActiveADRStatuses, ADRStatuses},
	} {
		for _, st := range tc.active {
			if !slices.Contains(tc.all, st) {
				t.Errorf("%s has %q, not in %q", tc.name, st, tc.all)
			}
		}
	}
}

func TestIssueAgents(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "ET")
	is, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "t", Agents: "where: x.go"})
	if err != nil || is.Agents != "where: x.go" {
		t.Fatalf("create: %+v, %v", is, err)
	}
	created := is.UpdatedAt
	later := created.Add(time.Hour)
	s.now = func() time.Time { return later }
	is, err = s.UpdateIssue(ctx, "ET-1", IssuePatch{Agents: ptr("groomed: abc")})
	if err != nil || is.Agents != "groomed: abc" || !is.UpdatedAt.Equal(created) {
		t.Errorf("agents-only patch: %+v, %v", is, err)
	}
	if got, _ := s.GetIssue(ctx, "ET-1"); got.Agents != "groomed: abc" || !got.UpdatedAt.Equal(created) {
		t.Errorf("get after agents patch: %+v", got)
	}
	is, err = s.UpdateIssue(ctx, "ET-1", IssuePatch{Agents: ptr(""), Body: ptr("b")})
	if err != nil || is.Agents != "" || !is.UpdatedAt.Equal(later) {
		t.Errorf("agents+body patch: %+v, %v", is, err)
	}
}

func TestJSONTags(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	p, err := s.CreateProject(ctx, Project{Key: "ET", Name: "Tracker"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var pm map[string]any
	if err := json.Unmarshal(raw, &pm); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"key", "name", "description", "glossary", "adrs", "notes", "kind", "created_at"} {
		if _, ok := pm[k]; !ok {
			t.Errorf("Project JSON missing key %q: %s", k, raw)
		}
	}

	ep, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "Epic", Kind: "epic"})
	if err != nil {
		t.Fatal(err)
	}
	is, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "Child", Epic: ep.Ref, Labels: []string{"core"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(is)
	if err != nil {
		t.Fatal(err)
	}
	var im map[string]any
	if err := json.Unmarshal(raw, &im); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ref", "project", "number", "title", "body", "agents", "status", "kind", "labels", "created_at", "updated_at", "epic"} {
		if _, ok := im[k]; !ok {
			t.Errorf("Issue JSON missing key %q: %s", k, raw)
		}
	}
	for _, omitted := range []string{"started_at", "finished_at", "progress", "children", "comments"} {
		if _, ok := im[omitted]; ok {
			t.Errorf("Issue JSON should omit %q when unset: %s", omitted, raw)
		}
	}

	if _, err := s.AddComment(ctx, ep.Ref, "dev", "kickoff"); err != nil {
		t.Fatal(err)
	}
	epFull, err := s.GetIssue(ctx, ep.Ref)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(epFull)
	if err != nil {
		t.Fatal(err)
	}
	var em map[string]any
	if err := json.Unmarshal(raw, &em); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"progress", "children", "comments"} {
		if _, ok := em[k]; !ok {
			t.Errorf("Epic JSON missing key %q: %s", k, raw)
		}
	}

	st, err := s.Stats(ctx, "", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var sm map[string]any
	if err := json.Unmarshal(raw, &sm); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"weeks", "open", "in_progress", "review", "lead_time", "cycle_time", "oldest_open"} {
		if _, ok := sm[k]; !ok {
			t.Errorf("Stats JSON missing key %q: %s", k, raw)
		}
	}
}
