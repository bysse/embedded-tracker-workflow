package server

import (
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/sessions"
)

func TestSessions(t *testing.T) {
	ts := newTestServer(t)
	if code, _ := do(t, ts, "POST", "/projects", js, `{"key":"ET","name":"embedded-tracker"}`); code != 201 {
		t.Fatalf("create project: %d", code)
	}
	for _, ev := range []string{
		`{"session_id":"a","event":"UserPromptSubmit","repo":"Embedded-Tracker"}`,
		`{"session_id":"b","event":"PreToolUse","tool":"Bash","repo":"other","issue":"ZZ-4"}`,
		`{"session_id":"c","event":"Stop","repo":"unknown"}`,
	} {
		if code, out := do(t, ts, "POST", "/sessions/events", js, ev); code != 204 {
			t.Fatalf("POST %s: %d %v", ev, code, out)
		}
	}
	if code, out := do(t, ts, "POST", "/sessions/events", js, `{"event":"Stop"}`); code != 400 {
		t.Errorf("no session_id: %d %v, want 400", code, out)
	}
	if code, _ := do(t, ts, "POST", "/sessions/events", "text/plain", `{"session_id":"x","event":"Stop"}`,
		"Sec-Fetch-Site", "cross-site", "Origin", "http://evil.example.com"); code != 403 {
		t.Errorf("cross-site POST: %d, want 403", code)
	}

	var all []sessions.Session
	if code := doInto(t, ts, "GET", "/sessions", "", "", &all); code != 200 || len(all) != 3 {
		t.Fatalf("GET /sessions: %d %+v", code, all)
	}
	projects := map[string]string{}
	for _, s := range all {
		projects[s.ID] = s.Project
	}
	if projects["a"] != "ET" || projects["b"] != "ZZ" || projects["c"] != "" {
		t.Errorf("projects %v", projects)
	}
	for _, ss := range all {
		if ss.ID == "b" && ss.Issue != "" {
			t.Errorf("session b shows %q, an issue that doesn't exist", ss.Issue)
		}
	}

	var et []sessions.Session
	if code := doInto(t, ts, "GET", "/sessions?project=et", "", "", &et); code != 200 || len(et) != 1 || et[0].ID != "a" {
		t.Errorf("GET /sessions?project=et: %d %+v", code, et)
	}
	if code := doInto(t, ts, "GET", "/sessions?project=NONE", "", "", &et); code != 200 || et == nil || len(et) != 0 {
		t.Errorf("GET /sessions?project=NONE: %d %#v, want an empty list", code, et)
	}

	if code, _ := do(t, ts, "POST", "/projects/ET/issues", js, `{"title":"t"}`); code != 201 {
		t.Fatalf("create issue: %d", code)
	}
	issueOf := func() string {
		t.Helper()
		var l []sessions.Session
		doInto(t, ts, "GET", "/sessions?project=ET", "", "", &l)
		if len(l) != 1 {
			t.Fatalf("sessions in ET: %+v", l)
		}
		return l[0].Issue
	}
	do(t, ts, "POST", "/sessions/events", js, `{"session_id":"a","event":"PreToolUse","issue":"ET-1"}`)
	if got := issueOf(); got != "ET-1" {
		t.Errorf("open issue: session shows %q, want ET-1", got)
	}
	do(t, ts, "PATCH", "/issues/ET-1", js, `{"status":"done"}`)
	if got := issueOf(); got != "" {
		t.Errorf("done issue: session shows %q, want none", got)
	}
}
