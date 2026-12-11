package client

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bysse/embedded-tracker-workflow/internal/sessions"
	"github.com/bysse/embedded-tracker-workflow/internal/store"
)

type recordedReq struct {
	Method string
	Path   string
	Query  string
	CType  string
	Body   []byte
}

func newMockServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, rec recordedReq)) (*httptest.Server, *[]recordedReq) {
	t.Helper()
	var reqs []recordedReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			dec := json.NewDecoder(r.Body)
			var raw json.RawMessage
			if err := dec.Decode(&raw); err == nil {
				body = raw
			}
		}
		rec := recordedReq{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			CType:  r.Header.Get("Content-Type"),
			Body:   body,
		}
		reqs = append(reqs, rec)
		handler(w, r, rec)
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestHealthzAndAPIError(t *testing.T) {
	var status int
	var respBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		if respBody != "" {
			_, _ = w.Write([]byte(respBody))
		}
	}))
	defer srv.Close()

	c := New(srv.URL + "/")
	ctx := context.Background()

	status = http.StatusOK
	respBody = `{"status":"ok","version":"1.2.3"}`
	if err := c.Healthz(ctx); err != nil {
		t.Fatalf("Healthz 200: %v", err)
	}

	status = http.StatusForbidden
	respBody = `{"error":"forbidden: 10.0.0.1 not in allowlist"}`
	var apiErr *APIError
	err := c.Healthz(ctx)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden ||
		apiErr.Message != "forbidden: 10.0.0.1 not in allowlist" {
		t.Fatalf("Healthz 403 JSON: got %v", err)
	}
	if want := "forbidden: 10.0.0.1 not in allowlist (HTTP 403)"; apiErr.Error() != want {
		t.Fatalf("APIError.Error() = %q, want %q", apiErr.Error(), want)
	}

	status = http.StatusBadGateway
	respBody = "  upstream error  "
	err = c.Healthz(ctx)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway || apiErr.Message != "upstream error" {
		t.Fatalf("Healthz 502 raw text: got %v", err)
	}

	status = http.StatusServiceUnavailable
	respBody = ""
	err = c.Healthz(ctx)
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable ||
		apiErr.Message != http.StatusText(http.StatusServiceUnavailable) {
		t.Fatalf("Healthz 503 empty body: got %v", err)
	}

	srv.Close()
	err = c.Healthz(ctx)
	if err == nil || errors.As(err, &apiErr) {
		t.Fatalf("Healthz server down: got %v, want non-API error", err)
	}
	if !strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("Healthz server down error %q should reference %q", err.Error(), srv.URL)
	}
}

func TestVersion(t *testing.T) {
	ctx := context.Background()
	payload := `{"status":"ok","version":"2.4.0"}`
	srv, _ := newMockServer(t, func(w http.ResponseWriter, r *http.Request, _ recordedReq) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	})

	c := New(srv.URL)
	v, err := c.Version(ctx)
	if err != nil || v != "2.4.0" {
		t.Fatalf("Version: got (%q, %v), want (%q, nil)", v, err, "2.4.0")
	}

	payload = `{"status":"ok"}`
	v, err = c.Version(ctx)
	if err != nil || v != "" {
		t.Fatalf("Version omitted: got (%q, %v), want (\"\", nil)", v, err)
	}

	payload = `{"status":"ok","version":"2.4.0","update":{"available":true,"current":"2.4.0","latest":"2.5.0","url":"https://github.com/o/r/releases/tag/2.5.0"}}`
	h, err := c.HealthzInfo(ctx)
	if err != nil || h.Version != "2.4.0" || h.Update == nil || !h.Update.Available || h.Update.Latest != "2.5.0" ||
		h.Update.URL != "https://github.com/o/r/releases/tag/2.5.0" {
		t.Fatalf("HealthzInfo with update: got (%+v, %v)", h, err)
	}
}

func TestUnixSocketTransport(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "tracker.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	httpSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/healthz":
				_, _ = w.Write([]byte(`{"status":"ok","version":"unix-1"}`))
			case "/projects":
				_, _ = w.Write([]byte(`[{"key":"ET","name":"Embedded Tracker"}]`))
			default:
				http.NotFound(w, r)
			}
		}),
	}
	defer httpSrv.Close()
	go func() { _ = httpSrv.Serve(ln) }()

	ctx := context.Background()
	c := New("unix://" + sock)

	if err := c.Healthz(ctx); err != nil {
		t.Fatalf("unix Healthz: %v", err)
	}
	if v, err := c.Version(ctx); err != nil || v != "unix-1" {
		t.Fatalf("unix Version: got (%q, %v)", v, err)
	}
	ps, raw, err := c.ListProjects(ctx)
	if err != nil || len(ps) != 1 || ps[0].Key != "ET" || len(raw) == 0 {
		t.Fatalf("unix ListProjects: got (%+v, %q, %v)", ps, string(raw), err)
	}

	httpSrv.Close()
	ln.Close()
	if err := c.Healthz(ctx); err == nil || !strings.Contains(err.Error(), "unix://"+sock) {
		t.Fatalf("unix closed error = %v, want socket path in message", err)
	}
}

func TestProjectMethods(t *testing.T) {
	ctx := context.Background()
	srv, reqs := newMockServer(t, func(w http.ResponseWriter, r *http.Request, _ recordedReq) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/projects":
			_, _ = w.Write([]byte(`[{"key":"ET","name":"Tracker"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/projects":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"key":"ET","name":"Tracker"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/projects/ET":
			_, _ = w.Write([]byte(`{"key":"ET","name":"Tracker"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/projects/ET":
			_, _ = w.Write([]byte(`{"key":"ET","name":"Updated"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/projects/ET":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unexpected"}`))
		}
	})
	c := New(srv.URL)

	ps, raw, err := c.ListProjects(ctx)
	if err != nil || len(ps) != 1 || ps[0].Key != "ET" || string(raw) != `[{"key":"ET","name":"Tracker"}]` {
		t.Fatalf("ListProjects: %+v, %s, %v", ps, raw, err)
	}

	created, raw, err := c.CreateProject(ctx, store.Project{Key: "ET", Name: "Tracker"})
	if err != nil || created.Key != "ET" || len(raw) == 0 {
		t.Fatalf("CreateProject: %+v, %s, %v", created, raw, err)
	}

	got, _, err := c.GetProject(ctx, "ET")
	if err != nil || got.Name != "Tracker" {
		t.Fatalf("GetProject: %+v, %v", got, err)
	}

	newName := "Updated"
	updated, _, err := c.UpdateProject(ctx, "ET", store.ProjectPatch{Name: &newName})
	if err != nil || updated.Name != "Updated" {
		t.Fatalf("UpdateProject: %+v, %v", updated, err)
	}

	if err := c.DeleteProject(ctx, "ET", false); err != nil {
		t.Fatalf("DeleteProject(force=false): %v", err)
	}
	if err := c.DeleteProject(ctx, "ET", true); err != nil {
		t.Fatalf("DeleteProject(force=true): %v", err)
	}

	if (*reqs)[1].CType != "application/json" {
		t.Errorf("CreateProject Content-Type = %q, want application/json", (*reqs)[1].CType)
	}
	if (*reqs)[4].Query != "" {
		t.Errorf("DeleteProject(force=false) query = %q, want empty", (*reqs)[4].Query)
	}
	if (*reqs)[5].Query != "force=1" {
		t.Errorf("DeleteProject(force=true) query = %q, want force=1", (*reqs)[5].Query)
	}
}

func TestIssueCommentLabelPruneAndStatsMethods(t *testing.T) {
	ctx := context.Background()
	srv, reqs := newMockServer(t, func(w http.ResponseWriter, r *http.Request, _ recordedReq) {
		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/issues" || r.URL.Path == "/projects/ET/issues"):
			_, _ = w.Write([]byte(`[{"ref":"ET-1","project":"ET","number":1,"title":"Bug"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/projects/ET/issues":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ref":"ET-2","project":"ET","number":2,"title":"Feat"}`))
		case r.Method == http.MethodPost && (r.URL.Path == "/issues/prune" || r.URL.Path == "/projects/ET/issues/prune"):
			_, _ = w.Write([]byte(`[{"ref":"ET-1"}]`))
		case r.Method == http.MethodGet && (r.URL.Path == "/labels" || r.URL.Path == "/projects/ET/labels"):
			_, _ = w.Write([]byte(`["auth","ui"]`))
		case r.Method == http.MethodGet && (r.URL.Path == "/stats" || r.URL.Path == "/projects/ET/stats"):
			_, _ = w.Write([]byte(`{"open":3,"in_progress":1,"review":2,"weeks":[],"oldest_open":[]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/issues/ET-1":
			_, _ = w.Write([]byte(`{"ref":"ET-1","title":"Bug"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/issues/ET-1":
			_, _ = w.Write([]byte(`{"ref":"ET-1","status":"done"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/issues/ET-1/comments":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":7,"author":"alice","body":"looks good"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := New(srv.URL)

	// Global ListIssues with filters
	issues, _, err := c.ListIssues(ctx, "", store.IssueFilter{
		Statuses: []string{"open", "in_progress"},
		Query:    "crash",
		Label:    "bug",
		Epic:     "ET-10",
	})
	if err != nil || len(issues) != 1 || issues[0].Ref != "ET-1" {
		t.Fatalf("ListIssues global: %+v, %v", issues, err)
	}
	if q := (*reqs)[0].Query; !strings.Contains(q, "status=open%2Cin_progress") ||
		!strings.Contains(q, "q=crash") || !strings.Contains(q, "label=bug") || !strings.Contains(q, "epic=ET-10") {
		t.Fatalf("ListIssues query = %q", q)
	}

	// Project-scoped ListIssues with no filters
	if _, _, err := c.ListIssues(ctx, "ET", store.IssueFilter{}); err != nil {
		t.Fatalf("ListIssues project: %v", err)
	}
	if (*reqs)[1].Path != "/projects/ET/issues" || (*reqs)[1].Query != "" {
		t.Fatalf("ListIssues project req = %+v", (*reqs)[1])
	}

	// CreateIssueWith
	is, _, err := c.CreateIssueWith(ctx, "ET", store.NewIssue{Title: "Feat", Labels: []string{"ui"}})
	if err != nil || is.Ref != "ET-2" {
		t.Fatalf("CreateIssueWith: %+v, %v", is, err)
	}

	// PruneIssues (global and project-scoped)
	pruned, _, err := c.PruneIssues(ctx, "", 30, true)
	if err != nil || len(pruned) != 1 || pruned[0].Ref != "ET-1" {
		t.Fatalf("PruneIssues global: %+v, %v", pruned, err)
	}
	var pruneBody map[string]any
	if err := json.Unmarshal((*reqs)[3].Body, &pruneBody); err != nil ||
		pruneBody["days"] != float64(30) || pruneBody["dry_run"] != true {
		t.Fatalf("PruneIssues body = %s, err = %v", (*reqs)[3].Body, err)
	}
	if _, _, err := c.PruneIssues(ctx, "ET", 7, false); err != nil {
		t.Fatalf("PruneIssues project: %v", err)
	}
	if (*reqs)[4].Path != "/projects/ET/issues/prune" {
		t.Fatalf("PruneIssues project path = %q", (*reqs)[4].Path)
	}

	// ListLabels (project and global)
	labels, _, err := c.ListLabels(ctx, "ET")
	if err != nil || !slices.Equal(labels, []string{"auth", "ui"}) {
		t.Fatalf("ListLabels project: %v, %v", labels, err)
	}
	if labels, _, err := c.ListLabels(ctx, ""); err != nil || len(labels) != 2 {
		t.Fatalf("ListLabels global: %v, %v", labels, err)
	}

	// Stats (global and project-scoped)
	st, _, err := c.Stats(ctx, "", "ui", 4)
	if err != nil || st.Open != 3 || st.InProgress != 1 || st.Review != 2 {
		t.Fatalf("Stats global: %+v, %v", st, err)
	}
	if (*reqs)[7].Path != "/stats" || !strings.Contains((*reqs)[7].Query, "label=ui") || !strings.Contains((*reqs)[7].Query, "weeks=4") {
		t.Fatalf("Stats global req = %+v", (*reqs)[7])
	}
	if _, _, err := c.Stats(ctx, "ET", "", 0); err != nil {
		t.Fatalf("Stats project: %v", err)
	}
	if (*reqs)[8].Path != "/projects/ET/stats" || (*reqs)[8].Query != "" {
		t.Fatalf("Stats project req = %+v", (*reqs)[8])
	}

	// GetIssue, UpdateIssue, AddComment
	got, _, err := c.GetIssue(ctx, "ET-1")
	if err != nil || got.Title != "Bug" {
		t.Fatalf("GetIssue: %+v, %v", got, err)
	}
	done := "done"
	upd, _, err := c.UpdateIssue(ctx, "ET-1", store.IssuePatch{Status: &done})
	if err != nil || upd.Status != "done" {
		t.Fatalf("UpdateIssue: %+v, %v", upd, err)
	}
	cmt, _, err := c.AddComment(ctx, "ET-1", "alice", "looks good")
	if err != nil || cmt.ID != 7 || cmt.Author != "alice" || cmt.Body != "looks good" {
		t.Fatalf("AddComment: %+v, %v", cmt, err)
	}
}

func TestADRAndSessionMethods(t *testing.T) {
	ctx := context.Background()
	srv, reqs := newMockServer(t, func(w http.ResponseWriter, r *http.Request, _ recordedReq) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/projects/ET/adrs":
			_, _ = w.Write([]byte(`[{"ref":"ET-ADR-1","title":"Use SQLite","status":"accepted"}]`))
		case r.Method == http.MethodPost && r.URL.Path == "/projects/ET/adrs":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ref":"ET-ADR-2","title":"API","status":"accepted"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/adrs/ET-ADR-1":
			_, _ = w.Write([]byte(`{"ref":"ET-ADR-1","title":"Use SQLite"}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/adrs/ET-ADR-1":
			_, _ = w.Write([]byte(`{"ref":"ET-ADR-1","status":"superseded"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/sessions/events":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/sessions":
			_, _ = w.Write([]byte(`[{"id":"s1","state":"working","project":"ET"}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	c := New(srv.URL)

	adrs, _, err := c.ListADRs(ctx, "ET", store.ADRFilter{Statuses: []string{"accepted"}, Query: "SQL"})
	if err != nil || len(adrs) != 1 || adrs[0].Ref != "ET-ADR-1" {
		t.Fatalf("ListADRs: %+v, %v", adrs, err)
	}
	if !strings.Contains((*reqs)[0].Query, "status=accepted") || !strings.Contains((*reqs)[0].Query, "q=SQL") {
		t.Fatalf("ListADRs query = %q", (*reqs)[0].Query)
	}

	created, _, err := c.CreateADR(ctx, "ET", "API", "Use HTTP", "")
	if err != nil || created.Ref != "ET-ADR-2" {
		t.Fatalf("CreateADR: %+v, %v", created, err)
	}

	got, _, err := c.GetADR(ctx, "ET-ADR-1")
	if err != nil || got.Title != "Use SQLite" {
		t.Fatalf("GetADR: %+v, %v", got, err)
	}

	sup := "superseded"
	upd, _, err := c.UpdateADR(ctx, "ET-ADR-1", store.ADRPatch{Status: &sup})
	if err != nil || upd.Status != "superseded" {
		t.Fatalf("UpdateADR: %+v, %v", upd, err)
	}

	if err := c.RecordSessionEvent(ctx, sessions.Event{SessionID: "s1", Event: "PreToolUse"}); err != nil {
		t.Fatalf("RecordSessionEvent: %v", err)
	}

	ss, _, err := c.ListSessions(ctx, "ET")
	if err != nil || len(ss) != 1 || ss[0].ID != "s1" {
		t.Fatalf("ListSessions: %+v, %v", ss, err)
	}
	if (*reqs)[5].Query != "project=ET" {
		t.Fatalf("ListSessions query = %q, want project=ET", (*reqs)[5].Query)
	}
}

func TestErrorAndRawResponseHandling(t *testing.T) {
	ctx := context.Background()
	srv, _ := newMockServer(t, func(w http.ResponseWriter, r *http.Request, _ recordedReq) {
		switch r.URL.Path {
		case "/projects/BADJSON":
			_, _ = w.Write([]byte(`{not valid json`))
		case "/projects/MISSING":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found: project MISSING"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	c := New(srv.URL)

	_, raw, err := c.GetProject(ctx, "BADJSON")
	if err == nil || !strings.Contains(err.Error(), "decoding response") {
		t.Fatalf("GetProject BADJSON err = %v, want decoding response error", err)
	}
	if string(raw) != `{not valid json` {
		t.Fatalf("GetProject BADJSON raw = %q", raw)
	}

	_, raw, err = c.GetProject(ctx, "MISSING")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound || apiErr.Message != "not found: project MISSING" {
		t.Fatalf("GetProject MISSING err = %v", err)
	}
	if string(raw) != `{"error":"not found: project MISSING"}` {
		t.Fatalf("GetProject MISSING raw = %q", raw)
	}
}
