package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bysse/embedded-tracker-workflow/internal/store"
	"github.com/bysse/embedded-tracker-workflow/internal/update"
)

const js = "application/json"

func newHandler(t *testing.T, allow []netip.Prefix, hosts ...string) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return New(st, allow, hosts, log.New(io.Discard, "", 0))
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(newHandler(t, DefaultAllow))
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, ts *httptest.Server, method, path, contentType, body string, hdr ...string) (int, map[string]any) {
	t.Helper()
	var out map[string]any
	code := doInto(t, ts, method, path, contentType, body, &out, hdr...)
	return code, out
}

func doInto(t *testing.T, ts *httptest.Server, method, path, contentType, body string, out any, hdr ...string) int {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode
}

func TestHealthz(t *testing.T) {
	ts := newTestServer(t)
	code, out := do(t, ts, "GET", "/healthz", "", "")
	if code != 200 || out["status"] != "ok" {
		t.Fatalf("GET /healthz: %d %v", code, out)
	}
	if v, ok := out["version"].(string); !ok || v == "" {
		t.Errorf("GET /healthz version: %#v, want non-empty string", out["version"])
	}
	if _, hasUpdate := out["update"]; hasUpdate {
		t.Errorf("GET /healthz should omit update when nil, got %#v", out["update"])
	}
}

func TestHealthzWithUpdate(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var current *update.Status
	h := New(st, DefaultAllow, nil, log.New(io.Discard, "", 0), WithUpdateCheck(func() *update.Status {
		return current
	}))
	ts := httptest.NewServer(h)
	defer ts.Close()

	code, out := do(t, ts, "GET", "/healthz", "", "")
	if code != 200 {
		t.Fatalf("GET /healthz: %d", code)
	}
	if _, hasUpdate := out["update"]; hasUpdate {
		t.Errorf("nil update should be omitted, got %#v", out["update"])
	}

	current = &update.Status{
		Available: true,
		Current:   "v1.0.0",
		Latest:    "v1.2.0",
		URL:       "https://github.com/bysse/embedded-tracker-workflow/releases/tag/v1.2.0",
	}
	code, out = do(t, ts, "GET", "/healthz", "", "")
	if code != 200 {
		t.Fatalf("GET /healthz: %d", code)
	}
	u, ok := out["update"].(map[string]any)
	if !ok {
		t.Fatalf("GET /healthz update = %#v, want object", out["update"])
	}
	if u["available"] != true || u["latest"] != "v1.2.0" || u["url"] != current.URL {
		t.Errorf("unexpected update payload: %#v", u)
	}
}

func TestAPIFlow(t *testing.T) {
	ts := newTestServer(t)

	if code, _ := do(t, ts, "POST", "/projects", "", `{"key":"ET","name":"Tracker"}`); code != 201 {
		t.Fatalf("create project: %d", code)
	}
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET"}`); code != 409 {
		t.Errorf("duplicate project: %d, want 409", code)
	}
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET","bogus":1}`); code != 400 {
		t.Errorf("unknown field: %d, want 400", code)
	}

	var projects []store.Project
	if code := doInto(t, ts, "GET", "/projects", "", "", &projects); code != 200 || !slices.ContainsFunc(projects, func(p store.Project) bool { return p.Key == "ET" && p.Name == "Tracker" }) {
		t.Fatalf("list projects: %d %+v", code, projects)
	}

	code, is := do(t, ts, "POST", "/projects/et/issues", js, `{"title":"First"}`)
	if code != 201 || is["ref"] != "ET-1" {
		t.Fatalf("create issue: %d %v", code, is)
	}
	if code, _ := do(t, ts, "POST", "/projects/NOPE/issues", js, `{"title":"x"}`); code != 404 {
		t.Errorf("issue in missing project: %d, want 404", code)
	}
	if code, _ := do(t, ts, "PATCH", "/issues/ET-1", js, `{"status":"wat"}`); code != 400 {
		t.Errorf("bad status: %d, want 400", code)
	}
	if code, is := do(t, ts, "PATCH", "/issues/ET-1", js, `{"status":"done"}`); code != 200 || is["status"] != "done" {
		t.Errorf("patch: %d %v", code, is)
	}

	var all []map[string]any
	if code := doInto(t, ts, "GET", "/issues?status=done", "", "", &all); code != 200 || len(all) != 1 || all[0]["ref"] != "ET-1" {
		t.Errorf("list all: %d %v", code, all)
	}
	var projIssues []map[string]any
	if code := doInto(t, ts, "GET", "/projects/ET/issues?q=First", "", "", &projIssues); code != 200 || len(projIssues) != 1 {
		t.Errorf("list project issues: %d %v", code, projIssues)
	}

	// Raw text comment (as curl -d would send) with ?author= and X-Author.
	code, c := do(t, ts, "POST", "/issues/ET-1/comments?author=bot", "application/x-www-form-urlencoded", "hello there")
	if code != 201 || c["body"] != "hello there" || c["author"] != "bot" {
		t.Errorf("raw comment: %d %v", code, c)
	}
	code, c = do(t, ts, "POST", "/issues/ET-1/comments", "text/plain", "from header", "X-Author", "hdr-user")
	if code != 201 || c["body"] != "from header" || c["author"] != "hdr-user" {
		t.Errorf("header author comment: %d %v", code, c)
	}
	if code, _ := do(t, ts, "POST", "/issues/ET-1/comments", js, `{"author":"me","body":"json"}`); code != 201 {
		t.Errorf("json comment: %d", code)
	}

	var comments []store.Comment
	if code := doInto(t, ts, "GET", "/issues/ET-1/comments", "", "", &comments); code != 200 || len(comments) != 3 {
		t.Errorf("list comments: %d %+v", code, comments)
	}

	code, is = do(t, ts, "GET", "/issues/ET-1", "", "")
	if code != 200 || len(is["comments"].([]any)) != 3 {
		t.Errorf("get issue: %d %v", code, is)
	}

	if code, _ := do(t, ts, "DELETE", "/projects/ET", "", ""); code != 409 {
		t.Errorf("delete non-empty: %d, want 409", code)
	}
	if code, _ := do(t, ts, "GET", "/issues/bad-ref-", "", ""); code != 400 {
		t.Errorf("bad ref: %d, want 400", code)
	}
	if code, _ := do(t, ts, "GET", "/nope", "", ""); code != 404 {
		t.Errorf("unknown path: %d, want 404", code)
	}
}

func TestProjectDocModes(t *testing.T) {
	ts := newTestServer(t)

	code, p := do(t, ts, "POST", "/projects", js, `{"key":"ET"}`)
	if code != 201 || p["glossary"] != "" || p["adrs"] != "" || p["notes"] != "" {
		t.Fatalf("create: %d %v", code, p)
	}
	code, p = do(t, ts, "PATCH", "/projects/ET", js, `{"glossary":"repo","adrs":"et","notes":"use tabs"}`)
	if code != 200 || p["glossary"] != "repo" || p["adrs"] != "et" || p["notes"] != "use tabs" {
		t.Errorf("set: %d %v", code, p)
	}
	for _, body := range []string{`{"glossary":"et"}`, `{"adrs":"wiki"}`} {
		if code, p := do(t, ts, "PATCH", "/projects/ET", js, body); code != 400 {
			t.Errorf("PATCH %s: %d %v, want 400", body, code, p)
		}
	}
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"OPS","adrs":"wiki"}`); code != 400 {
		t.Errorf("create with bad mode: %d, want 400", code)
	}
	code, p = do(t, ts, "PATCH", "/projects/ET", js, `{"adrs":""}`)
	if code != 200 || p["glossary"] != "repo" || p["adrs"] != "" || p["notes"] != "use tabs" {
		t.Errorf("clear adrs: %d %v", code, p)
	}
	code, p = do(t, ts, "GET", "/projects/ET", "", "")
	if code != 200 || p["glossary"] != "repo" || p["adrs"] != "" || p["notes"] != "use tabs" {
		t.Errorf("get: %d %v", code, p)
	}
}

func TestADRAPI(t *testing.T) {
	ts := newTestServer(t)
	listRefs := func(query string) (int, []string) {
		t.Helper()
		var as []map[string]any
		code := doInto(t, ts, "GET", "/projects/ET/adrs"+query, "", "", &as)
		refs := []string{}
		for _, a := range as {
			refs = append(refs, a["ref"].(string))
		}
		return code, refs
	}

	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET"}`); code != 201 {
		t.Fatalf("create project: %d", code)
	}
	code, a := do(t, ts, "POST", "/projects/et/adrs", js, `{"title":"Use SQLite","body":"modernc, no cgo"}`)
	if code != 201 || a["ref"] != "ET-ADR-1" || a["status"] != "accepted" || a["project"] != "ET" {
		t.Fatalf("create: %d %v", code, a)
	}
	if code, a := do(t, ts, "POST", "/projects/ET/adrs", js, `{"title":"Tokens","status":"deprecated"}`); code != 201 || a["ref"] != "ET-ADR-2" || a["status"] != "deprecated" {
		t.Errorf("create with status: %d %v", code, a)
	}
	for body, want := range map[string]int{
		`{"title":""}`:                   400,
		`{"title":"x","status":"bogus"}`: 400,
		`{"title":"x","bogus":1}`:        400,
		`{"title":"x","status":"open"}`:  400,
	} {
		if code, _ := do(t, ts, "POST", "/projects/ET/adrs", js, body); code != want {
			t.Errorf("POST %s: %d, want %d", body, code, want)
		}
	}
	if code, _ := do(t, ts, "POST", "/projects/NOPE/adrs", js, `{"title":"x"}`); code != 404 {
		t.Errorf("ADR in missing project: %d, want 404", code)
	}

	if code, a := do(t, ts, "GET", "/adrs/et-adr-1", "", ""); code != 200 || a["title"] != "Use SQLite" || a["body"] != "modernc, no cgo" {
		t.Errorf("get: %d %v", code, a)
	}
	if code, _ := do(t, ts, "GET", "/adrs/ET-ADR-9", "", ""); code != 404 {
		t.Errorf("missing ADR: %d, want 404", code)
	}
	if code, _ := do(t, ts, "GET", "/adrs/ET-1", "", ""); code != 400 {
		t.Errorf("issue ref as ADR ref: %d, want 400", code)
	}

	if code, a := do(t, ts, "PATCH", "/adrs/ET-ADR-1", js, `{"status":"superseded","title":"Use modernc SQLite"}`); code != 200 || a["status"] != "superseded" || a["title"] != "Use modernc SQLite" || a["body"] != "modernc, no cgo" {
		t.Errorf("patch: %d %v", code, a)
	}
	if code, _ := do(t, ts, "PATCH", "/adrs/ET-ADR-1", js, `{"status":"wat"}`); code != 400 {
		t.Errorf("patch bad status: %d, want 400", code)
	}
	if code, _ := do(t, ts, "PATCH", "/adrs/ET-ADR-9", js, `{"status":"accepted"}`); code != 404 {
		t.Errorf("patch missing: %d, want 404", code)
	}
	if code, _ := do(t, ts, "POST", "/projects/ET/adrs", js, `{"title":"Squash merges"}`); code != 201 {
		t.Fatalf("create ADR: %d", code)
	}

	for query, want := range map[string][]string{
		"":                              {"ET-ADR-1", "ET-ADR-2", "ET-ADR-3"},
		"?status=accepted":              {"ET-ADR-3"},
		"?status=superseded,deprecated": {"ET-ADR-1", "ET-ADR-2"},
		"?status=+superseded+,,":        {"ET-ADR-1"},
		"?q=sqlite":                     {"ET-ADR-1"},
		"?q=no+cgo&status=superseded":   {"ET-ADR-1"},
		"?q=nothing+matches":            {},
	} {
		if code, got := listRefs(query); code != 200 || strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("list %q: %d %v, want %v", query, code, got, want)
		}
	}
	if code, _ := listRefs("?status=open"); code != 400 {
		t.Errorf("list bad status: %d, want 400", code)
	}
	if code, _ := do(t, ts, "GET", "/projects/NOPE/adrs", "", ""); code != 404 {
		t.Errorf("list missing project: %d, want 404", code)
	}
}

func TestIssueLabelsAPI(t *testing.T) {
	ts := newTestServer(t)
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET"}`); code != 201 {
		t.Fatalf("create project: %d", code)
	}
	code, is := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"Login","labels":["UI","auth"]}`)
	if code != 201 || !slices.Equal(anyToStrings(is["labels"]), []string{"auth", "ui"}) {
		t.Fatalf("create issue: %d %v", code, is)
	}
	if code, _ := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"Plain"}`); code != 201 {
		t.Fatalf("create plain issue: %d", code)
	}
	if code, _ := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"x","labels":["a,b"]}`); code != 400 {
		t.Errorf("bad label: %d, want 400", code)
	}

	var got []store.Issue
	if code := doInto(t, ts, "GET", "/projects/ET/issues?label=ui", "", "", &got); code != 200 || len(got) != 1 || got[0].Ref != "ET-1" {
		t.Errorf("label filter: %d %+v", code, got)
	}
	var ls []string
	if code := doInto(t, ts, "GET", "/projects/ET/labels", "", "", &ls); code != 200 || !slices.Equal(ls, []string{"auth", "ui"}) {
		t.Errorf("list labels: %d %v", code, ls)
	}
	if code, is := do(t, ts, "PATCH", "/issues/ET-2", js, `{"labels":["api"]}`); code != 200 || len(is["labels"].([]any)) != 1 {
		t.Errorf("patch labels: %d %v", code, is)
	}
	if code, is := do(t, ts, "GET", "/issues/ET-2", "", ""); code != 200 || is["labels"].([]any)[0] != "api" {
		t.Errorf("get labels: %d %v", code, is)
	}
}

func anyToStrings(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, len(raw))
	for i, item := range raw {
		out[i], _ = item.(string)
	}
	return out
}

func TestAllLabels(t *testing.T) {
	ts := newTestServer(t)
	var ls []string
	if code := doInto(t, ts, "GET", "/labels", "", "", &ls); code != 200 || ls == nil || len(ls) != 0 {
		t.Errorf("no labels: %d %#v, want 200 []", code, ls)
	}
	for _, p := range []string{"ET", "AB"} {
		if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"`+p+`"}`); code != 201 {
			t.Fatalf("create %s: %d", p, code)
		}
	}
	do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"a","labels":["ui","auth"]}`)
	do(t, ts, "POST", "/projects/AB/issues", js, `{"title":"b","labels":["ui","infra"]}`)
	if code := doInto(t, ts, "GET", "/labels", "", "", &ls); code != 200 || !slices.Equal(ls, []string{"auth", "infra", "ui"}) {
		t.Errorf("all labels: %d %v", code, ls)
	}
	if code := doInto(t, ts, "GET", "/projects/AB/labels", "", "", &ls); code != 200 || !slices.Equal(ls, []string{"infra", "ui"}) {
		t.Errorf("project labels: %d %v", code, ls)
	}
	if code, _ := do(t, ts, "GET", "/projects/NOPE/labels", "", ""); code != 404 {
		t.Errorf("unknown project: %d, want 404", code)
	}
}

func TestStatsAPI(t *testing.T) {
	ts := newTestServer(t)
	for _, p := range []string{"ET", "AB"} {
		if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"`+p+`"}`); code != 201 {
			t.Fatalf("create %s: %d", p, code)
		}
	}
	do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"a","labels":["ui"]}`)
	do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"b"}`)
	do(t, ts, "POST", "/projects/AB/issues", js, `{"title":"c","labels":["ui"]}`)
	do(t, ts, "PATCH", "/issues/ET-1", js, `{"status":"done"}`)

	var st store.Stats
	if code := doInto(t, ts, "GET", "/stats", "", "", &st); code != 200 || len(st.Weeks) != defaultStatsWeeks ||
		st.Open != 2 || st.LeadTime.Count != 1 || st.Weeks[len(st.Weeks)-1].Opened != 3 {
		t.Errorf("all stats: %d %+v", code, st)
	}
	st = store.Stats{}
	if code := doInto(t, ts, "GET", "/projects/ET/stats?label=ui&weeks=2", "", "", &st); code != 200 || len(st.Weeks) != 2 ||
		st.Open != 0 || st.Weeks[1].Opened != 1 || st.Weeks[1].Done != 1 {
		t.Errorf("ET ui stats: %d %+v", code, st)
	}
	for path, want := range map[string]int{
		"/projects/NOPE/stats": 404,
		"/stats?weeks=x":       400,
		"/stats?weeks=0":       400,
	} {
		if code, _ := do(t, ts, "GET", path, "", ""); code != want {
			t.Errorf("GET %s: %d, want %d", path, code, want)
		}
	}
}

func TestPruneIssuesAPI(t *testing.T) {
	ts := newTestServer(t)
	for _, p := range []string{"ET", "AB"} {
		if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"`+p+`"}`); code != 201 {
			t.Fatalf("create %s: %d", p, code)
		}
	}
	for _, k := range []string{"ET", "ET", "ET", "AB", "AB"} {
		if code, _ := do(t, ts, "POST", "/projects/"+k+"/issues", js, `{"title":"t"}`); code != 201 {
			t.Fatalf("create issue in %s: %d", k, code)
		}
	}
	for _, ref := range []string{"ET-1", "ET-3", "AB-1"} {
		if code, _ := do(t, ts, "PATCH", "/issues/"+ref, js, `{"status":"done"}`); code != 200 {
			t.Fatalf("mark %s done: %d", ref, code)
		}
	}
	refs := func(is []*store.Issue) []string {
		out := []string{}
		for _, i := range is {
			out = append(out, i.Ref)
		}
		return out
	}

	var pruned []*store.Issue
	if code := doInto(t, ts, "POST", "/projects/ET/issues/prune", js, `{"days":1}`, &pruned); code != 200 || len(pruned) != 0 {
		t.Errorf("prune 1 day: %d %q, want none", code, refs(pruned))
	}
	if code := doInto(t, ts, "POST", "/issues/prune", js, `{"days":0,"dry_run":true}`, &pruned); code != 200 || !slices.Equal(refs(pruned), []string{"AB-1", "ET-1"}) {
		t.Errorf("dry run: %d %q", code, refs(pruned))
	}
	if code := doInto(t, ts, "POST", "/projects/ET/issues/prune", js, `{"days":0}`, &pruned); code != 200 || !slices.Equal(refs(pruned), []string{"ET-1"}) {
		t.Errorf("prune ET: %d %q", code, refs(pruned))
	}
	if code, _ := do(t, ts, "GET", "/issues/ET-1", "", ""); code != 404 {
		t.Errorf("ET-1 after prune: %d, want 404", code)
	}
	if code, _ := do(t, ts, "GET", "/issues/AB-1", "", ""); code != 200 {
		t.Errorf("AB-1 after ET prune: %d, want 200", code)
	}
	if code, _ := do(t, ts, "POST", "/projects/NOPE/issues/prune", js, `{"days":0,"dry_run":true}`); code != 404 {
		t.Errorf("unknown project: %d, want 404", code)
	}
	if code, _ := do(t, ts, "POST", "/issues/prune", js, `{"days":-1,"dry_run":true}`); code != 400 {
		t.Errorf("negative days: %d, want 400", code)
	}
	if code, _ := do(t, ts, "POST", "/issues/prune", js, `{"dry_run":true}`); code != 400 {
		t.Errorf("no days: %d, want 400", code)
	}
}

func TestAllowlist(t *testing.T) {
	extra, err := ParseAllow("10.9.0.0/16, 192.168.1.50")
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, append(append([]netip.Prefix{}, DefaultAllow...), extra...))
	cases := map[string]int{
		"127.0.0.1:5555":       200,
		"[::1]:5555":           200,
		"[::ffff:127.0.0.1]:1": 200,
		"172.28.0.2:5555":      200,
		"172.17.0.5:5555":      200,
		"192.168.65.3:5555":    200,
		"10.9.3.4:5555":        200,
		"192.168.1.50:5555":    200,
		"192.168.1.51:5555":    403,
		"10.1.2.3:5555":        403,
		"8.8.8.8:5555":         403,
		"[2001:db8::1]:5555":   403,
		"not-an-addr":          403,
	}
	for addr, want := range cases {
		req := httptest.NewRequest("GET", "/healthz", nil)
		req.RemoteAddr = addr
		req.Host = "localhost:7878"
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("%s: got %d, want %d", addr, rec.Code, want)
		}
	}
}

func TestParseAllow(t *testing.T) {
	all, err := ParseAllow("all")
	if err != nil || len(all) != 2 || !all[0].Contains(netip.MustParseAddr("8.8.8.8")) {
		t.Errorf("all: %v %v", all, err)
	}
	if p, _ := ParseAllow(""); len(p) != 0 {
		t.Errorf("empty: %v", p)
	}
	for _, bad := range []string{"nope", "10.0.0.0/99", "1.2.3"} {
		if _, err := ParseAllow(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
	_, err = ParseAllow("127.0.0.1, 10.0.0.0/99")
	if err == nil || !strings.Contains(err.Error(), `"10.0.0.0/99"`) {
		t.Errorf("error should name the bad entry: %v", err)
	}
}

func TestResponseControllerThroughMiddleware(t *testing.T) {
	var flushErr error
	srv := &Server{log: log.New(io.Discard, "", 0)}
	h := srv.logging(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flushErr = http.NewResponseController(w).Flush()
	}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if flushErr != nil {
		t.Fatalf("Flush through logging middleware: %v", flushErr)
	}
	if !rr.Flushed {
		t.Error("underlying writer was not flushed")
	}
}

func TestUnixSocketSkipsAllowlist(t *testing.T) {
	h := newHandler(t, nil)
	sock := filepath.Join(t.TempDir(), "t.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ConnContext: ConnContext}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	uc := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		},
	}
	resp, err := uc.Post("http://unix/projects", js, strings.NewReader(`{"key":"ET"}`))
	if err != nil {
		t.Fatalf("over unix socket: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("over unix socket status: %d, want 201", resp.StatusCode)
	}

	tcp := httptest.NewServer(h)
	t.Cleanup(tcp.Close)
	if code, _ := do(t, tcp, "GET", "/projects", "", ""); code != 403 {
		t.Errorf("tcp with empty allowlist: %d, want 403", code)
	}
}

func TestUI(t *testing.T) {
	ts := newTestServer(t)
	for path, ctype := range map[string]string{
		"/":             "text/html",
		"/ui/app.js":    "text/javascript",
		"/ui/style.css": "text/css",
	} {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), ctype) {
			t.Errorf("%s: %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Errorf("%s: CSP %q", path, csp)
		}
		if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", path, nosniff)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control %q", path, cc)
		}
	}
	if code, _ := do(t, ts, "GET", "/ui/nope.js", "", ""); code != 404 {
		t.Errorf("missing asset: %d, want 404", code)
	}
}

func TestHostCheck(t *testing.T) {
	h := newHandler(t, DefaultAllow, "tracker.lan", "devbox.example.com.")
	cases := map[string]int{
		"localhost:7878":            200,
		"LOCALHOST":                 200,
		"et.localhost:7878":         200,
		"127.0.0.1:7878":            200,
		"[::1]:7878":                200,
		"172.17.0.1:7878":           200,
		"host.docker.internal:7878": 200,
		"evil.example.com:7878":     403,
		"localhost.evil.com":        403,
		"tracker.lan:7878":          200,
		"Tracker.LAN.":              200,
		"devbox.example.com":        200,
		"x.tracker.lan":             403,
		"tracker.lan.evil.com":      403,
	}
	for host, want := range cases {
		req := httptest.NewRequest("GET", "/projects", nil)
		req.RemoteAddr = "127.0.0.1:5555"
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %s: got %d, want %d", host, rec.Code, want)
		}
	}
}

func TestUnixSocketSkipsHostCheck(t *testing.T) {
	h := newHandler(t, DefaultAllow)
	req := httptest.NewRequest("GET", "/projects", nil)
	req = req.WithContext(context.WithValue(req.Context(), unixConnKey{}, true))
	req.Host = "unix"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("unix socket with Host unix: %d, want 200", rec.Code)
	}
}

func TestParseHosts(t *testing.T) {
	got, err := ParseHosts(" Tracker.LAN. ,,devbox_1.example.com")
	if err != nil || strings.Join(got, ",") != "tracker.lan,devbox_1.example.com" {
		t.Errorf("ParseHosts = %q, %v", got, err)
	}
	for _, bad := range []string{"tracker.lan:7878", "*.example.lan", "a b", "http://x"} {
		if _, err := ParseHosts(bad); err == nil {
			t.Errorf("ParseHosts(%q): expected error", bad)
		}
	}
}

func TestCrossOrigin(t *testing.T) {
	ts := newTestServer(t)
	if code, _ := do(t, ts, "POST", "/projects", "text/plain", `{"key":"EV","name":"Evil"}`,
		"Sec-Fetch-Site", "cross-site", "Origin", "http://evil.example.com"); code != 403 {
		t.Errorf("cross-site POST: %d, want 403", code)
	}
	if code, _ := do(t, ts, "POST", "/projects", "text/plain", `{"key":"EV","name":"Evil"}`,
		"Origin", "http://evil.example.com"); code != 403 {
		t.Errorf("cross-origin POST without Sec-Fetch-Site: %d, want 403", code)
	}
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET","name":"Tracker"}`,
		"Sec-Fetch-Site", "same-origin", "Origin", ts.URL); code != 201 {
		t.Errorf("same-origin POST: %d, want 201", code)
	}
	if code, _ := do(t, ts, "POST", "/issues/ET-1/comments", "text/plain", "x"); code != 404 {
		t.Errorf("curl-style POST: %d, want 404 (passes the guard)", code)
	}
	if code, _ := do(t, ts, "GET", "/projects", "", "", "Sec-Fetch-Site", "cross-site"); code != 200 {
		t.Errorf("cross-site GET: %d, want 200", code)
	}
}
