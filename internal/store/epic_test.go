package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func refsOf(is []*Issue) []string {
	out := []string{}
	for _, i := range is {
		out = append(out, i.Ref)
	}
	return out
}

func childRefs(cs []*Child) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Ref)
	}
	return out
}

func TestSchemaProjectKinds(t *testing.T) {
	if got := checkValues(t, migrations[6], "kind"); !slices.Equal(got, ProjectKinds) {
		t.Errorf("schema CHECK kind = %q, ProjectKinds = %q", got, ProjectKinds)
	}
}

func TestProjectKind(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	p, err := s.CreateProject(ctx, Project{Key: "ET"})
	if err != nil || p.Kind != "normal" {
		t.Fatalf("default kind: %+v, %v", p, err)
	}
	if p, err := s.CreateProject(ctx, Project{Key: "ROAD", Kind: "epic"}); err != nil || p.Kind != "epic" {
		t.Fatalf("epic project: %+v, %v", p, err)
	}
	if _, err := s.CreateProject(ctx, Project{Key: "BAD", Kind: "board"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("create bad kind: got %v, want ErrInvalid", err)
	}
	for _, k := range []string{"board", ""} {
		if _, err := s.UpdateProject(ctx, "ET", ProjectPatch{Kind: ptr(k)}); !errors.Is(err, ErrInvalid) {
			t.Errorf("patch kind %q: got %v, want ErrInvalid", k, err)
		}
	}
	if p, err := s.GetProject(ctx, "EPIC"); err != nil || p.Kind != "epic" || p.Name != "Epics" {
		t.Errorf("EPIC on a new DB: %+v, %v", p, err)
	}

	epic := mustIssue(t, s, "ROAD", "Big thing", "", nil)
	child, err := s.CreateIssueWith(ctx, "ET", NewIssue{Title: "part", Epic: epic.Ref})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, "ROAD", ProjectPatch{Kind: ptr("normal")}); !errors.Is(err, ErrConflict) {
		t.Errorf("epic project with children to normal: got %v, want ErrConflict", err)
	}
	if _, err := s.UpdateProject(ctx, "ET", ProjectPatch{Kind: ptr("epic")}); !errors.Is(err, ErrConflict) {
		t.Errorf("project with children to epic: got %v, want ErrConflict", err)
	}
	if _, err := s.UpdateIssue(ctx, child.Ref, IssuePatch{Epic: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if p, err := s.UpdateProject(ctx, "ROAD", ProjectPatch{Kind: ptr("normal")}); err != nil || p.Kind != "normal" {
		t.Errorf("switch without children: %+v, %v", p, err)
	}
	if p, err := s.UpdateProject(ctx, "ROAD", ProjectPatch{Kind: ptr("epic")}); err != nil || p.Kind != "epic" {
		t.Errorf("switch back: %+v, %v", p, err)
	}
}

func TestEpicLinks(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")
	epic := mustIssue(t, s, "EPIC", "Launch", "", nil)
	if epic.Progress == nil || *epic.Progress != (Progress{}) || epic.Epic != "" {
		t.Errorf("new epic: %+v", epic)
	}
	plain := mustIssue(t, s, "AA", "plain", "", nil)
	if plain.Progress != nil {
		t.Errorf("progress on a normal issue: %+v", plain.Progress)
	}

	a, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "a", Epic: "epic-1"})
	if err != nil || a.Epic != "EPIC-1" {
		t.Fatalf("create child: %+v, %v", a, err)
	}
	b := mustIssue(t, s, "BB", "b", "", nil)
	if b, err = s.UpdateIssue(ctx, b.Ref, IssuePatch{Epic: ptr("EPIC-1")}); err != nil || b.Epic != "EPIC-1" {
		t.Fatalf("link by patch: %+v, %v", b, err)
	}

	for name, in := range map[string]struct{ key, epic string }{
		"missing epic":      {"AA", "EPIC-9"},
		"not an epic":       {"AA", plain.Ref},
		"epic with an epic": {"EPIC", "EPIC-1"},
		"bad ref":           {"AA", "nope"},
	} {
		if _, err := s.CreateIssueWith(ctx, in.key, NewIssue{Title: "x", Epic: in.epic}); !errors.Is(err, ErrInvalid) {
			t.Errorf("create, %s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.UpdateIssue(ctx, plain.Ref, IssuePatch{Epic: ptr(plain.Ref)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("patch to a non-epic: got %v, want ErrInvalid", err)
	}
	if _, err := s.UpdateIssue(ctx, epic.Ref, IssuePatch{Epic: ptr(epic.Ref)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("patch epic onto itself: got %v, want ErrInvalid", err)
	}

	c := mustIssue(t, s, "BB", "c", "", nil)
	d := mustIssue(t, s, "BB", "d", "", nil)
	for ref, st := range map[string]string{c.Ref: "done", d.Ref: "closed"} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Epic: ptr("EPIC-1"), Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetIssue(ctx, "EPIC-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"AA-2", "BB-1", "BB-2", "BB-3"}; !slices.Equal(childRefs(got.Children), want) {
		t.Errorf("children = %q, want %q", childRefs(got.Children), want)
	}
	if ch := got.Children[2]; ch.Status != "done" || ch.Title != "c" {
		t.Errorf("child summary = %+v", ch)
	}
	if want := (Progress{Done: 1, Total: 3, Closed: 1}); *got.Progress != want {
		t.Errorf("progress = %+v, want %+v", *got.Progress, want)
	}
	list, err := s.ListIssues(ctx, "", IssueFilter{Epic: "epic-1", Statuses: ActiveStatuses})
	if want := []string{"AA-2", "BB-1"}; err != nil || !slices.Equal(refsOf(list), want) {
		t.Errorf("filter by epic = %q, %v; want %q", refsOf(list), err, want)
	}
	if list, _ := s.ListIssues(ctx, "EPIC", IssueFilter{}); len(list) != 1 || list[0].Progress == nil || list[0].Progress.Total != 3 {
		t.Errorf("progress in list: %+v", list)
	}
	if _, err := s.ListIssues(ctx, "", IssueFilter{Epic: "EPIC-9"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("filter by missing epic: got %v, want ErrNotFound", err)
	}

	if got, err = s.UpdateIssue(ctx, "EPIC-1", IssuePatch{Status: ptr("closed")}); err != nil || len(got.Children) != 4 {
		t.Errorf("closed epic: %+v, %v", got, err)
	}
	if a, _ := s.GetIssue(ctx, a.Ref); a.Epic != "EPIC-1" || a.Status != "open" {
		t.Errorf("child of closed epic: %+v", a)
	}

	if a, err := s.UpdateIssue(ctx, a.Ref, IssuePatch{Epic: ptr("")}); err != nil || a.Epic != "" {
		t.Errorf("clear: %+v, %v", a, err)
	}
	if got, _ := s.GetIssue(ctx, "EPIC-1"); len(got.Children) != 3 {
		t.Errorf("children after clear = %q", childRefs(got.Children))
	}
	if b, err := s.UpdateIssue(ctx, b.Ref, IssuePatch{Title: ptr("b2")}); err != nil || b.Epic != "EPIC-1" {
		t.Errorf("title patch: %+v, %v", b, err)
	}
}

func TestPruneEpics(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return start }
	mustIssue(t, s, "EPIC", "e1", "", nil)
	mustIssue(t, s, "EPIC", "e2", "", nil)
	mustIssue(t, s, "EPIC", "last", "", nil)
	for _, e := range []string{"EPIC-1", "EPIC-2"} {
		if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "c", Epic: e}); err != nil {
			t.Fatal(err)
		}
	}
	mustIssue(t, s, "AA", "last", "", nil)
	for ref, st := range map[string]string{"EPIC-1": "done", "AA-2": "done"} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return start.Add(100 * 24 * time.Hour) }
	if is, err := s.PruneIssues(ctx, "", time.Hour, false); err != nil || len(is) != 0 {
		t.Errorf("prune with unfinished epic or child = %q, %v; want none", refsOf(is), err)
	}
	for _, ref := range []string{"AA-1", "EPIC-2"} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr("closed")}); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return start.Add(200 * 24 * time.Hour) }
	is, err := s.PruneIssues(ctx, "", time.Hour, false)
	if want := []string{"AA-1", "AA-2", "EPIC-1", "EPIC-2"}; err != nil || !slices.Equal(refsOf(is), want) {
		t.Errorf("prune once finished = %q, %v; want %q", refsOf(is), err, want)
	}
}

func TestDeleteEpicProjectUnlinksChildren(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustIssue(t, s, "EPIC", "e", "", nil)
	if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "c", Epic: "EPIC-1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProject(ctx, "EPIC", true); err != nil {
		t.Fatal(err)
	}
	if c, err := s.GetIssue(ctx, "AA-1"); err != nil || c.Epic != "" {
		t.Errorf("child after epic project rm -f: %+v, %v", c, err)
	}
}

func openAt(t *testing.T, n int, setup ...string) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range append(append(slices.Clone(migrations[:n]), fmt.Sprintf("PRAGMA user_version = %d", n)), setup...) {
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
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrate007(t *testing.T) {
	ctx := context.Background()
	t.Run("converts EPIC", func(t *testing.T) {
		s := openAt(t, 6,
			`INSERT INTO projects (key, name, created_at) VALUES ('EPIC', 'Big efforts', '2026-01-02T03:04:05Z')`,
			`INSERT INTO projects (key, name, created_at) VALUES ('ET', 'Tracker', '2026-01-02T03:04:05Z')`,
			`INSERT INTO issues (project_id, number, title, created_at, updated_at)
			 VALUES (1, 1, 'Launch', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`)
		ps, err := s.ListProjects(ctx)
		if err != nil || len(ps) != 2 {
			t.Fatalf("projects: %+v, %v", ps, err)
		}
		if p := ps[0]; p.Key != "EPIC" || p.Name != "Big efforts" || p.Kind != "epic" {
			t.Errorf("EPIC = %+v", p)
		}
		if ps[1].Kind != "normal" {
			t.Errorf("ET = %+v", ps[1])
		}
		if is, err := s.GetIssue(ctx, "EPIC-1"); err != nil || is.Title != "Launch" || is.Progress == nil {
			t.Errorf("EPIC-1 = %+v, %v", is, err)
		}
	})
	t.Run("creates EPIC", func(t *testing.T) {
		s := openAt(t, 6,
			`INSERT INTO projects (key, name, created_at) VALUES ('ET', 'Tracker', '2026-01-02T03:04:05Z')`)
		p, err := s.GetProject(ctx, "EPIC")
		if err != nil || p.Name != "Epics" || p.Kind != "epic" || p.CreatedAt.IsZero() {
			t.Errorf("EPIC = %+v, %v", p, err)
		}
	})
}

func TestSchemaIssueKinds(t *testing.T) {
	if got := checkValues(t, migrations[8], "kind"); !slices.Equal(got, IssueKinds) {
		t.Errorf("schema CHECK kind = %q, IssueKinds = %q", got, IssueKinds)
	}
}

func TestIssueKind(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustProject(t, s, "BB")
	if is := mustIssue(t, s, "AA", "plain", "", nil); is.Kind != "normal" {
		t.Errorf("default kind = %q", is.Kind)
	}
	if is := mustIssue(t, s, "EPIC", "big", "", nil); is.Kind != "epic" {
		t.Errorf("kind in an epic project = %q", is.Kind)
	}
	epic, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "effort", Kind: "epic"})
	if err != nil || epic.Kind != "epic" || epic.Progress == nil {
		t.Fatalf("create epic-kind issue: %+v, %v", epic, err)
	}

	for name, in := range map[string]struct {
		key string
		in  NewIssue
	}{
		"unknown kind":             {"AA", NewIssue{Title: "x", Kind: "story"}},
		"normal in epic project":   {"EPIC", NewIssue{Title: "x", Kind: "normal"}},
		"cross-project child":      {"BB", NewIssue{Title: "x", Epic: epic.Ref}},
		"epic as child":            {"AA", NewIssue{Title: "x", Kind: "epic", Epic: "EPIC-1"}},
		"epic as in-project child": {"AA", NewIssue{Title: "x", Kind: "epic", Epic: epic.Ref}},
	} {
		if _, err := s.CreateIssueWith(ctx, in.key, in.in); !errors.Is(err, ErrInvalid) {
			t.Errorf("create, %s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := s.UpdateIssue(ctx, "EPIC-1", IssuePatch{Kind: ptr("normal")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("patch kind normal in an epic project: got %v, want ErrInvalid", err)
	}
	if _, err := s.UpdateIssue(ctx, "AA-1", IssuePatch{Kind: ptr("story")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("patch unknown kind: got %v, want ErrInvalid", err)
	}
	if _, err := s.UpdateIssue(ctx, epic.Ref, IssuePatch{Epic: ptr("EPIC-1")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("in-project epic as child: got %v, want ErrInvalid", err)
	}

	c1, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "c1", Epic: epic.Ref})
	if err != nil || c1.Epic != epic.Ref {
		t.Fatalf("same-project child: %+v, %v", c1, err)
	}
	if _, err := s.UpdateIssue(ctx, "AA-1", IssuePatch{Epic: ptr(epic.Ref), Status: ptr("done")}); err != nil {
		t.Fatalf("link by patch: %v", err)
	}
	got, err := s.GetIssue(ctx, epic.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"AA-1", "AA-3"}; !slices.Equal(childRefs(got.Children), want) {
		t.Errorf("children = %q, want %q", childRefs(got.Children), want)
	}
	if want := (Progress{Done: 1, Total: 2}); *got.Progress != want {
		t.Errorf("progress = %+v, want %+v", *got.Progress, want)
	}
	if list, _ := s.ListIssues(ctx, "AA", IssueFilter{}); len(list) != 3 || list[0].Kind != "normal" || list[1].Kind != "epic" || list[1].Progress == nil {
		t.Errorf("kinds in list: %+v", list)
	}

	if _, err := s.UpdateIssue(ctx, c1.Ref, IssuePatch{Kind: ptr("epic")}); !errors.Is(err, ErrConflict) {
		t.Errorf("child to epic: got %v, want ErrConflict", err)
	}
	if _, err := s.UpdateIssue(ctx, epic.Ref, IssuePatch{Kind: ptr("normal")}); !errors.Is(err, ErrConflict) {
		t.Errorf("epic with children to normal: got %v, want ErrConflict", err)
	}
	if is, err := s.UpdateIssue(ctx, c1.Ref, IssuePatch{Kind: ptr("epic"), Epic: ptr("")}); err != nil || is.Kind != "epic" || is.Epic != "" {
		t.Errorf("unlink and become an epic: %+v, %v", is, err)
	}
	if _, err := s.UpdateIssue(ctx, "AA-1", IssuePatch{Epic: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if is, err := s.UpdateIssue(ctx, epic.Ref, IssuePatch{Kind: ptr("normal")}); err != nil || is.Kind != "normal" || is.Progress != nil {
		t.Errorf("epic without children to normal: %+v, %v", is, err)
	}
}

func TestIssueKindProjectSwitch(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	mustIssue(t, s, "AA", "plain", "", nil)
	if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "effort", Kind: "epic"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, "AA", ProjectPatch{Kind: ptr("epic")}); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListIssues(ctx, "AA", IssueFilter{}); list[0].Kind != "epic" || list[1].Kind != "epic" {
		t.Errorf("kinds in epic project: %q, %q", list[0].Kind, list[1].Kind)
	}
	if _, err := s.UpdateProject(ctx, "AA", ProjectPatch{Kind: ptr("normal")}); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListIssues(ctx, "AA", IssueFilter{}); list[0].Kind != "normal" || list[1].Kind != "epic" {
		t.Errorf("kinds after switching back: %q, %q", list[0].Kind, list[1].Kind)
	}
	if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "c", Epic: "AA-2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateProject(ctx, "AA", ProjectPatch{Kind: ptr("epic")}); !errors.Is(err, ErrConflict) {
		t.Errorf("to epic with in-project children: got %v, want ErrConflict", err)
	}
}

func TestPruneInProjectEpics(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	mustProject(t, s, "AA")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return start }
	for _, title := range []string{"e1", "e2"} {
		if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: title, Kind: "epic"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []string{"AA-1", "AA-2"} {
		if _, err := s.CreateIssueWith(ctx, "AA", NewIssue{Title: "c", Epic: e}); err != nil {
			t.Fatal(err)
		}
	}
	mustIssue(t, s, "AA", "last", "", nil)
	for ref, st := range map[string]string{"AA-1": "done", "AA-4": "done"} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return start.Add(100 * 24 * time.Hour) }
	if is, err := s.PruneIssues(ctx, "AA", time.Hour, false); err != nil || len(is) != 0 {
		t.Errorf("prune with unfinished epic or child = %q, %v; want none", refsOf(is), err)
	}
	for _, ref := range []string{"AA-3", "AA-2"} {
		if _, err := s.UpdateIssue(ctx, ref, IssuePatch{Status: ptr("closed")}); err != nil {
			t.Fatal(err)
		}
	}
	s.now = func() time.Time { return start.Add(200 * 24 * time.Hour) }
	is, err := s.PruneIssues(ctx, "AA", time.Hour, false)
	if want := []string{"AA-1", "AA-2", "AA-3", "AA-4"}; err != nil || !slices.Equal(refsOf(is), want) {
		t.Errorf("prune once finished = %q, %v; want %q", refsOf(is), err, want)
	}
}

func TestMigrate009(t *testing.T) {
	s := openAt(t, 8,
		`INSERT INTO projects (key, name, created_at) VALUES ('ET', 'Tracker', '2026-01-02T03:04:05Z')`,
		`INSERT INTO issues (project_id, number, title, created_at, updated_at)
		 VALUES ((SELECT id FROM projects WHERE key = 'ET'), 1, 'old', '2026-01-02T03:04:05Z', '2026-01-02T03:04:05Z')`)
	if is, err := s.GetIssue(context.Background(), "ET-1"); err != nil || is.Kind != "normal" || is.Progress != nil {
		t.Errorf("ET-1 = %+v, %v", is, err)
	}
}
