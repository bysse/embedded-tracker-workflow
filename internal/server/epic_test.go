package server

import (
	"maps"
	"slices"
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/store"
)

func TestEpics(t *testing.T) {
	ts := newTestServer(t)

	if code, p := do(t, ts, "POST", "/projects", js, `{"key":"ROAD","kind":"epic"}`); code != 201 || p["kind"] != "epic" {
		t.Errorf("create epic project: %d %v", code, p)
	}
	if code, p := do(t, ts, "POST", "/projects", js, `{"key":"ET"}`); code != 201 || p["kind"] != "normal" {
		t.Errorf("create project: %d %v", code, p)
	}
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"BAD","kind":"board"}`); code != 400 {
		t.Errorf("bad kind: %d, want 400", code)
	}
	if code, p := do(t, ts, "PATCH", "/projects/ROAD", js, `{"kind":"normal"}`); code != 200 || p["kind"] != "normal" {
		t.Errorf("patch kind: %d %v", code, p)
	}
	if code, _ := do(t, ts, "PATCH", "/projects/ROAD", js, `{"kind":"epic"}`); code != 200 {
		t.Errorf("patch kind back: %d", code)
	}

	if code, is := do(t, ts, "POST", "/projects/ROAD/issues", js, `{"title":"Launch"}`); code != 201 || is["progress"] == nil {
		t.Errorf("create epic: %d %v", code, is)
	}
	if code, is := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"a","epic":"ROAD-1"}`); code != 201 || is["epic"] != "ROAD-1" {
		t.Errorf("create child: %d %v", code, is)
	}
	code, b := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"b"}`)
	if code != 201 || b["epic"] != nil {
		t.Fatalf("create b: %d %v", code, b)
	}
	if code, b := do(t, ts, "PATCH", "/issues/ET-2", js, `{"epic":"ROAD-1","status":"closed"}`); code != 200 || b["epic"] != "ROAD-1" {
		t.Errorf("patch epic: %d %v", code, b)
	}
	if code, _ := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"c","epic":"ROAD-1"}`); code != 201 {
		t.Fatalf("create c: %d", code)
	}
	if code, _ := do(t, ts, "PATCH", "/issues/ET-3", js, `{"status":"done"}`); code != 200 {
		t.Errorf("finish c: %d", code)
	}
	for name, body := range map[string]string{
		"missing epic":       `{"title":"x","epic":"ROAD-9"}`,
		"not an epic":        `{"title":"x","epic":"ET-1"}`,
		"malformed epic ref": `{"title":"x","epic":"road"}`,
	} {
		if code, _ := do(t, ts, "POST", "/projects/ET/issues", js, body); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if code, _ := do(t, ts, "PATCH", "/issues/ROAD-1", js, `{"epic":"ROAD-1"}`); code != 400 {
		t.Errorf("epic with an epic: %d, want 400", code)
	}

	code, epic := do(t, ts, "GET", "/issues/ROAD-1", "", "")
	pr, _ := epic["progress"].(map[string]any)
	if code != 200 || pr["done"] != 1.0 || pr["total"] != 2.0 || pr["closed"] != 1.0 {
		t.Errorf("progress: %d %v", code, epic["progress"])
	}
	kids, _ := epic["children"].([]any)
	if len(kids) != 3 {
		t.Fatalf("children: %v", epic["children"])
	}
	if k := kids[1].(map[string]any); k["ref"] != "ET-2" || k["status"] != "closed" || k["title"] != "b" {
		t.Errorf("child: %v", k)
	}
	if code, is := do(t, ts, "GET", "/issues/ET-1", "", ""); code != 200 || is["children"] != nil || is["progress"] != nil {
		t.Errorf("child has epic fields: %v", is)
	}

	refs := func(is []*store.Issue) []string {
		out := []string{}
		for _, i := range is {
			out = append(out, i.Ref)
		}
		return out
	}
	var filtered []*store.Issue
	if code := doInto(t, ts, "GET", "/issues?epic=ROAD-1&status=open,in_progress,review", "", "", &filtered); code != 200 || !slices.Equal(refs(filtered), []string{"ET-1"}) {
		t.Errorf("filter: %d %q", code, refs(filtered))
	}
	if code := doInto(t, ts, "GET", "/projects/ET/issues?epic=road-1", "", "", &filtered); code != 200 || !slices.Equal(refs(filtered), []string{"ET-1", "ET-2", "ET-3"}) {
		t.Errorf("filter in project: %d %q", code, refs(filtered))
	}
	if code, _ := do(t, ts, "GET", "/issues?epic=ROAD-9", "", ""); code != 404 {
		t.Errorf("filter by missing epic: %d, want 404", code)
	}

	if code, _ := do(t, ts, "PATCH", "/projects/ROAD", js, `{"kind":"normal"}`); code != 409 {
		t.Errorf("switch with children: %d, want 409", code)
	}
	if code, is := do(t, ts, "PATCH", "/issues/ET-1", js, `{"epic":""}`); code != 200 || is["epic"] != nil {
		t.Errorf("clear epic: %d %v", code, is)
	}
}

func TestIssueKinds(t *testing.T) {
	ts := newTestServer(t)
	for _, r := range [][2]string{
		{"/projects", `{"key":"AA"}`},
		{"/projects", `{"key":"BB"}`},
		{"/projects", `{"key":"ROAD","kind":"epic"}`},
		{"/projects/ROAD/issues", `{"title":"Launch"}`},
	} {
		if code, _ := do(t, ts, "POST", r[0], js, r[1]); code != 201 {
			t.Fatalf("POST %s %s: %d", r[0], r[1], code)
		}
	}

	if code, is := do(t, ts, "POST", "/projects/AA/issues", js, `{"title":"effort","kind":"epic"}`); code != 201 || is["kind"] != "epic" || is["progress"] == nil {
		t.Errorf("create epic-kind issue: %d %v", code, is)
	}
	code, child := do(t, ts, "POST", "/projects/AA/issues", js, `{"title":"part","epic":"AA-1"}`)
	if code != 201 || child["epic"] != "AA-1" || child["kind"] != "normal" {
		t.Fatalf("same-project child: %d %v", code, child)
	}
	for name, r := range map[string][3]string{
		"unknown kind":            {"POST", "/projects/AA/issues", `{"title":"x","kind":"story"}`},
		"normal in epic project":  {"POST", "/projects/ROAD/issues", `{"title":"x","normal":"true"}`},
		"explicit normal in epic": {"POST", "/projects/ROAD/issues", `{"title":"x","kind":"normal"}`},
		"cross-project child":     {"POST", "/projects/BB/issues", `{"title":"x","epic":"AA-1"}`},
		"epic as child":           {"POST", "/projects/AA/issues", `{"title":"x","kind":"epic","epic":"ROAD-1"}`},
		"patch unknown kind":      {"PATCH", "/issues/AA-2", `{"kind":"story"}`},
		"patch epic project":      {"PATCH", "/issues/ROAD-1", `{"kind":"normal"}`},
		"patch epic as child":     {"PATCH", "/issues/AA-1", `{"epic":"ROAD-1"}`},
	} {
		if code, _ := do(t, ts, r[0], r[1], js, r[2]); code != 400 {
			t.Errorf("%s: %d, want 400", name, code)
		}
	}
	if code, _ := do(t, ts, "PATCH", "/issues/AA-2", js, `{"kind":"epic"}`); code != 409 {
		t.Errorf("child to epic: %d, want 409", code)
	}
	if code, _ := do(t, ts, "PATCH", "/issues/AA-1", js, `{"kind":"normal"}`); code != 409 {
		t.Errorf("epic with children to normal: %d, want 409", code)
	}

	code, epic := do(t, ts, "GET", "/issues/AA-1", "", "")
	if kids, _ := epic["children"].([]any); code != 200 || epic["kind"] != "epic" || len(kids) != 1 {
		t.Errorf("show epic: %d %v", code, epic)
	}
	var list []map[string]any
	if code := doInto(t, ts, "GET", "/issues", "", "", &list); code != 200 || len(list) != 3 {
		t.Fatalf("list: %d %v", code, list)
	}
	kinds := map[string]any{}
	for _, is := range list {
		kinds[is["ref"].(string)] = is["kind"]
	}
	if want := map[string]any{"AA-1": "epic", "AA-2": "normal", "ROAD-1": "epic"}; !maps.Equal(kinds, want) {
		t.Errorf("kinds in list = %v, want %v", kinds, want)
	}

	if code, is := do(t, ts, "PATCH", "/issues/AA-2", js, `{"kind":"epic","epic":""}`); code != 200 || is["kind"] != "epic" {
		t.Errorf("unlink and become an epic: %d %v", code, is)
	}
	if code, is := do(t, ts, "PATCH", "/issues/AA-1", js, `{"kind":"normal"}`); code != 200 || is["kind"] != "normal" || is["progress"] != nil {
		t.Errorf("epic without children to normal: %d %v", code, is)
	}
}

func TestDeleteEpicProject(t *testing.T) {
	ts := newTestServer(t)
	for _, r := range [][2]string{
		{"/projects", `{"key":"ROAD","kind":"epic"}`},
		{"/projects", `{"key":"ET"}`},
		{"/projects/ROAD/issues", `{"title":"Launch"}`},
		{"/projects/ET/issues", `{"title":"a","epic":"ROAD-1"}`},
	} {
		if code, _ := do(t, ts, "POST", r[0], js, r[1]); code != 201 {
			t.Fatalf("POST %s %s: %d", r[0], r[1], code)
		}
	}

	if code, _ := do(t, ts, "DELETE", "/projects/ROAD", "", ""); code != 409 {
		t.Errorf("delete without force: %d, want 409", code)
	}
	if code, _ := do(t, ts, "DELETE", "/projects/ROAD?force=1", "", ""); code != 204 {
		t.Fatalf("delete with force: %d, want 204", code)
	}
	var ps []map[string]any
	if code := doInto(t, ts, "GET", "/projects", "", "", &ps); code != 200 || slices.ContainsFunc(ps, func(p map[string]any) bool { return p["key"] == "ROAD" }) {
		t.Errorf("projects after delete: %d %v", code, ps)
	}
	if code, is := do(t, ts, "GET", "/issues/ET-1", "", ""); code != 200 || is["epic"] != nil {
		t.Errorf("child after delete: %d %v", code, is)
	}
}
