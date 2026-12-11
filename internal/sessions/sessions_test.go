package sessions

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func newClockRegistry() (*Registry, func(time.Duration)) {
	r := New()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	return r, func(d time.Duration) { now = now.Add(d) }
}

func recordMust(t *testing.T, r *Registry, ev Event) {
	t.Helper()
	if err := r.Record(ev); err != nil {
		t.Fatalf("Record(%+v) failed: %v", ev, err)
	}
}

func singleSession(t *testing.T, r *Registry) Session {
	t.Helper()
	list := r.List(nil)
	if len(list) != 1 {
		t.Fatalf("List() returned %d sessions, want 1: %+v", len(list), list)
	}
	return list[0]
}

func TestStateTransitionsAndMetadata(t *testing.T) {
	r, advance := newClockRegistry()

	steps := []struct {
		ev    Event
		state string
	}{
		{Event{Event: "SessionStart", Repo: "sample-repo", Dir: "worktree", Host: "devbox"}, Idle},
		{Event{Event: "UserPromptSubmit"}, Working},
		{Event{Event: "PreToolUse", Tool: "Bash"}, Working},
		{Event{Event: "Notification", Notification: "permission_prompt"}, Waiting},
		{Event{Event: "PostToolUse", Tool: "Bash"}, Working},
		{Event{Event: "PreToolUse", Tool: "AskUserQuestion"}, Waiting},
		{Event{Event: "PostToolUse", Tool: "AskUserQuestion"}, Working},
		{Event{Event: "PreToolUse", Tool: "ExitPlanMode"}, Waiting},
		{Event{Event: "Notification", Notification: "auth_success"}, Waiting},
		{Event{Event: "PostToolUse"}, Working},
		{Event{Event: "Notification", Notification: "elicitation_dialog"}, Waiting},
		{Event{Event: "Notification", Notification: "idle_prompt"}, Idle},
		{Event{Event: "PostToolUse", Tool: "view_file"}, Working},
		{Event{Event: "Stop"}, Idle},
	}

	for i, step := range steps {
		ev := step.ev
		ev.SessionID = "s1"
		advance(time.Second)
		recordMust(t, r, ev)

		s := singleSession(t, r)
		if s.State != step.state {
			t.Fatalf("step %d (%s/%s): state = %q, want %q", i, ev.Event, ev.Tool+ev.Notification, s.State, step.state)
		}
	}

	s := singleSession(t, r)
	if s.Repo != "sample-repo" || s.Dir != "worktree" || s.Host != "devbox" || s.Tool != "view_file" {
		t.Errorf("metadata mismatch: %+v", s)
	}
	if !s.Seen.After(s.Started) {
		t.Errorf("expected Seen (%v) after Started (%v)", s.Seen, s.Started)
	}

	// PostToolUse with empty tool preserves prior tool.
	recordMust(t, r, Event{SessionID: "s1", Event: "PostToolUse"})
	if got := singleSession(t, r).Tool; got != "view_file" {
		t.Errorf("PostToolUse without Tool overwrote tool: got %q, want %q", got, "view_file")
	}

	// SessionEnd removes the session immediately.
	recordMust(t, r, Event{SessionID: "s1", Event: "SessionEnd"})
	if list := r.List(nil); len(list) != 0 {
		t.Errorf("after SessionEnd: got %+v, want empty", list)
	}
	// SessionEnd for unknown session is a no-op without error.
	recordMust(t, r, Event{SessionID: "unknown", Event: "SessionEnd"})
}

func TestIssueTrackingAndProjectResolution(t *testing.T) {
	r, _ := newClockRegistry()

	recordMust(t, r, Event{SessionID: "s", Event: "PreToolUse", Issue: "et-3", Repo: "repo"})
	if s := singleSession(t, r); s.Issue != "ET-3" || s.Project != "ET" {
		t.Fatalf("after issue start: issue=%q project=%q", s.Issue, s.Project)
	}

	// Issue key wins over repo-derived project key.
	list := r.List(func(repo string) string { return "RP" })
	if list[0].Project != "ET" {
		t.Errorf("project = %q, want ET (from issue)", list[0].Project)
	}

	// Finishing a different issue leaves the session's current issue intact.
	recordMust(t, r, Event{SessionID: "s", Event: "PreToolUse", Issue: "ET-9", IssueDone: true})
	if s := singleSession(t, r); s.Issue != "ET-3" {
		t.Errorf("after finishing unrelated issue: issue=%q, want ET-3", s.Issue)
	}

	// Finishing the active issue clears it and falls back to repo lookup.
	recordMust(t, r, Event{SessionID: "s", Event: "PreToolUse", Issue: "et-3", IssueDone: true})
	list = r.List(func(repo string) string {
		if repo == "repo" {
			return "RP"
		}
		return ""
	})
	if list[0].Issue != "" || list[0].Project != "RP" {
		t.Errorf("after finishing ET-3: issue=%q project=%q, want empty and RP", list[0].Issue, list[0].Project)
	}

	// Multi-ref completion clears matching issue regardless of case or position.
	recordMust(t, r, Event{SessionID: "s", Event: "PreToolUse", Issue: "ET-4"})
	recordMust(t, r, Event{
		SessionID: "s",
		Event:     "PreToolUse",
		Issue:     "ET-5",
		IssueDone: true,
		Finished:  []string{"ET-1", "et-4", "ET-5"},
	})
	if s := singleSession(t, r); s.Issue != "" {
		t.Errorf("after multi-ref finish: issue=%q, want empty", s.Issue)
	}
}

func TestStaleAndForget(t *testing.T) {
	r, advance := newClockRegistry()
	recordMust(t, r, Event{SessionID: "busy", Event: "UserPromptSubmit"})
	recordMust(t, r, Event{SessionID: "idle", Event: "Stop"})

	// Exactly at staleAfter boundary, Working is not yet Stale.
	advance(staleAfter)
	for _, s := range r.List(nil) {
		want := map[string]string{"busy": Working, "idle": Idle}[s.ID]
		if s.State != want {
			t.Errorf("at staleAfter %s: state=%q, want %q", s.ID, s.State, want)
		}
	}

	// Past staleAfter, Working is reported as Stale while Idle stays Idle.
	advance(time.Second)
	for _, s := range r.List(nil) {
		want := map[string]string{"busy": Stale, "idle": Idle}[s.ID]
		if s.State != want {
			t.Errorf("past staleAfter %s: state=%q, want %q", s.ID, s.State, want)
		}
	}

	// Refreshing busy keeps it alive while idle expires past forgetAfter.
	recordMust(t, r, Event{SessionID: "busy", Event: "PreToolUse", Tool: "Read"})
	advance(forgetAfter - staleAfter)
	list := r.List(nil)
	if len(list) != 1 || list[0].ID != "busy" || list[0].State != Stale {
		t.Errorf("after idle expiration: got %+v", list)
	}

	// Past forgetAfter from last busy event drops busy as well.
	advance(staleAfter + time.Second)
	if list := r.List(nil); len(list) != 0 {
		t.Errorf("after full forgetAfter: got %+v, want empty", list)
	}
}

func TestForgetIdleAntigravity(t *testing.T) {
	r, advance := newClockRegistry()
	recordMust(t, r, Event{SessionID: "agy-idle", Event: "Stop", Agent: Antigravity})
	recordMust(t, r, Event{SessionID: "agy-busy", Event: "UserPromptSubmit", Agent: Antigravity})
	recordMust(t, r, Event{SessionID: "default-idle", Event: "Stop"})

	advance(forgetIdleAntigravity + time.Second)
	list := r.List(nil)
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	slices.Sort(ids)
	if want := []string{"agy-busy", "default-idle"}; !slices.Equal(ids, want) {
		t.Fatalf("remaining sessions = %v, want %v", ids, want)
	}
	for _, s := range list {
		if s.ID == "agy-busy" && s.Agent != Antigravity {
			t.Errorf("agy-busy lost agent: got %q, want %q", s.Agent, Antigravity)
		}
	}
}

func TestListOrdering(t *testing.T) {
	r, advance := newClockRegistry()
	recordMust(t, r, Event{SessionID: "a", Event: "Notification", Notification: "permission_prompt"})
	advance(time.Minute)
	recordMust(t, r, Event{SessionID: "b", Event: "Stop"})
	advance(time.Minute)
	recordMust(t, r, Event{SessionID: "c", Event: "UserPromptSubmit"})
	// Same timestamp tie-breaker between d and c (both non-waiting, equal Seen).
	recordMust(t, r, Event{SessionID: "d", Event: "UserPromptSubmit"})

	var ids []string
	for _, s := range r.List(nil) {
		ids = append(ids, s.ID)
	}
	if got := strings.Join(ids, ","); got != "a,c,d,b" {
		t.Errorf("order = %s, want a,c,d,b", got)
	}
}

func TestValidationAndCapacityLimits(t *testing.T) {
	r, advance := newClockRegistry()

	cases := []struct {
		name string
		ev   Event
	}{
		{"empty session_id", Event{Event: "Stop"}},
		{"too many finished", Event{SessionID: "s", Event: "PreToolUse", IssueDone: true, Finished: make([]string, MaxFinished+1)}},
		{"oversized session_id", Event{SessionID: strings.Repeat("x", maxField+1), Event: "Stop"}},
		{"oversized event", Event{SessionID: "s", Event: strings.Repeat("x", maxField+1)}},
		{"oversized repo", Event{SessionID: "s", Event: "Stop", Repo: strings.Repeat("x", maxField+1)}},
		{"oversized dir", Event{SessionID: "s", Event: "Stop", Dir: strings.Repeat("x", maxField+1)}},
		{"oversized host", Event{SessionID: "s", Event: "Stop", Host: strings.Repeat("x", maxField+1)}},
		{"oversized tool", Event{SessionID: "s", Event: "Stop", Tool: strings.Repeat("x", maxField+1)}},
		{"oversized notification", Event{SessionID: "s", Event: "Stop", Notification: strings.Repeat("x", maxField+1)}},
		{"oversized issue", Event{SessionID: "s", Event: "Stop", Issue: strings.Repeat("x", maxField+1)}},
		{"oversized agent", Event{SessionID: "s", Event: "Stop", Agent: strings.Repeat("x", maxField+1)}},
		{"oversized finished item", Event{SessionID: "s", Event: "Stop", Finished: []string{strings.Repeat("x", maxField+1)}}},
	}
	for _, tc := range cases {
		if err := r.Record(tc.ev); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}

	// Exact boundary values are accepted.
	recordMust(t, r, Event{
		SessionID: "ok",
		Event:     "Stop",
		Repo:      strings.Repeat("r", maxField),
		Finished:  make([]string, MaxFinished),
	})
	recordMust(t, r, Event{SessionID: "ok", Event: "SessionEnd"})

	// Exceeding maxSessions evicts the oldest session.
	for i := range maxSessions + 1 {
		recordMust(t, r, Event{SessionID: fmt.Sprintf("sess-%03d", i), Event: "Stop"})
		advance(time.Second)
	}
	list := r.List(nil)
	if len(list) != maxSessions {
		t.Fatalf("len(List) = %d, want %d", len(list), maxSessions)
	}
	for _, s := range list {
		if s.ID == "sess-000" {
			t.Error("oldest session sess-000 should have been evicted")
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	evIn := Event{
		SessionID:    "s1",
		Event:        "PreToolUse",
		Repo:         "my-repo",
		Dir:          "dir",
		Host:         "host",
		Tool:         "Bash",
		Notification: "permission_prompt",
		Issue:        "ET-12",
		IssueDone:    true,
		Finished:     []string{"ET-11", "ET-12"},
		Agent:        Antigravity,
	}
	rawEv, err := json.Marshal(evIn)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	var evMap map[string]any
	if err := json.Unmarshal(rawEv, &evMap); err != nil {
		t.Fatalf("unmarshal event map: %v", err)
	}
	for _, key := range []string{"session_id", "event", "repo", "dir", "host", "tool", "notification", "issue", "issue_done", "finished", "agent"} {
		if _, ok := evMap[key]; !ok {
			t.Errorf("missing JSON key %q in Event", key)
		}
	}

	r, _ := newClockRegistry()
	recordMust(t, r, Event{
		SessionID: "s1",
		Event:     "PreToolUse",
		Repo:      "my-repo",
		Dir:       "dir",
		Host:      "host",
		Tool:      "Bash",
		Issue:     "ET-12",
		Agent:     Antigravity,
	})
	s := singleSession(t, r)
	rawSess, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal session: %v", err)
	}
	var sMap map[string]any
	if err := json.Unmarshal(rawSess, &sMap); err != nil {
		t.Fatalf("unmarshal session map: %v", err)
	}
	for _, key := range []string{"id", "state", "repo", "project", "dir", "host", "agent", "tool", "issue", "started_at", "seen_at"} {
		if _, ok := sMap[key]; !ok {
			t.Errorf("missing JSON key %q in Session", key)
		}
	}
}

func TestConcurrency(t *testing.T) {
	r := New()
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			id := fmt.Sprintf("worker-%d", worker)
			for i := range 50 {
				if err := r.Record(Event{
					SessionID: id,
					Event:     "PreToolUse",
					Tool:      "Bash",
					Repo:      "repo",
					Issue:     fmt.Sprintf("ET-%d", i%5+1),
				}); err != nil {
					t.Errorf("Record failed: %v", err)
				}
				_ = r.List(func(repo string) string { return "PROJ" })
			}
			_ = r.Record(Event{SessionID: id, Event: "SessionEnd"})
		}(g)
	}
	wg.Wait()
	if list := r.List(nil); len(list) != 0 {
		t.Errorf("expected empty registry after all sessions ended, got %d", len(list))
	}
}
