// Package sessions tracks active coding agent sessions in memory: their
// current execution state, metadata, and associated issue ref. Sessions report
// lifecycle and tool events via hooks; the registry never calls back into them.
package sessions

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Session states.
const (
	Working = "working" // actively running a turn
	Waiting = "waiting" // blocked waiting for user input or approval
	Idle    = "idle"    // turn finished; waiting for the next user prompt
	Stale   = "stale"   // was working, but has not reported within staleAfter
)

// Antigravity is the Event.Agent value used by Antigravity sessions.
const Antigravity = "antigravity"

// MaxFinished caps the number of issue refs in Event.Finished.
const MaxFinished = 50

const (
	staleAfter            = 15 * time.Minute
	forgetAfter           = 6 * time.Hour
	forgetIdleAntigravity = 30 * time.Minute
	maxSessions           = 200
	maxField              = 256
)

// Event represents a single hook event reported by an agent session.
type Event struct {
	SessionID    string   `json:"session_id"`
	Event        string   `json:"event"`
	Repo         string   `json:"repo,omitempty"`
	Dir          string   `json:"dir,omitempty"`
	Host         string   `json:"host,omitempty"`
	Tool         string   `json:"tool,omitempty"`
	Notification string   `json:"notification,omitempty"`
	Issue        string   `json:"issue,omitempty"`
	IssueDone    bool     `json:"issue_done,omitempty"`
	Finished     []string `json:"finished,omitempty"`
	Agent        string   `json:"agent,omitempty"`
}

// Session describes the tracked state and metadata for one agent session.
type Session struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Repo    string    `json:"repo,omitempty"`
	Project string    `json:"project,omitempty"`
	Dir     string    `json:"dir,omitempty"`
	Host    string    `json:"host,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Tool    string    `json:"tool,omitempty"`
	Issue   string    `json:"issue,omitempty"`
	Started time.Time `json:"started_at"`
	Seen    time.Time `json:"seen_at"`
}

// Registry maintains the in-memory set of tracked sessions safely across
// concurrent callers. Use New to construct a Registry.
type Registry struct {
	mu       sync.Mutex
	sessions map[string]*Session
	now      func() time.Time
}

// New returns an initialized, ready-to-use session Registry.
func New() *Registry {
	return &Registry{
		sessions: make(map[string]*Session),
		now:      time.Now,
	}
}

// Record validates and applies a hook event to the registry. It returns an
// error only if the event violates structural or size constraints.
func (r *Registry) Record(ev Event) error {
	if err := validateEvent(ev); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	r.pruneExpired(now)

	if ev.Event == "SessionEnd" {
		delete(r.sessions, ev.SessionID)
		return nil
	}

	s := r.getOrCreate(ev.SessionID, now)
	s.Seen = now
	s.Repo = cmp.Or(ev.Repo, s.Repo)
	s.Dir = cmp.Or(ev.Dir, s.Dir)
	s.Host = cmp.Or(ev.Host, s.Host)
	s.Agent = cmp.Or(ev.Agent, s.Agent)

	updateIssue(s, ev)
	applyTransition(s, ev)
	return nil
}

// List returns snapshots of active sessions ordered with waiting sessions
// first, then by most recent activity, and finally by session ID. If an
// active issue ref does not specify a project prefix, project is called outside
// the lock to derive the project key from the repository name.
func (r *Registry) List(project func(repo string) string) []Session {
	r.mu.Lock()
	now := r.now()
	r.pruneExpired(now)

	out := make([]Session, 0, len(r.sessions))
	for _, s := range r.sessions {
		snapshot := *s
		if snapshot.State == Working && now.Sub(snapshot.Seen) > staleAfter {
			snapshot.State = Stale
		}
		out = append(out, snapshot)
	}
	r.mu.Unlock()

	for i := range out {
		if key, _, ok := strings.Cut(out[i].Issue, "-"); ok {
			out[i].Project = key
		} else if out[i].Repo != "" && project != nil {
			out[i].Project = project(out[i].Repo)
		}
	}

	slices.SortFunc(out, func(a, b Session) int {
		return cmp.Or(
			cmp.Compare(statePriority(a.State), statePriority(b.State)),
			b.Seen.Compare(a.Seen),
			cmp.Compare(a.ID, b.ID),
		)
	})
	return out
}

func validateEvent(ev Event) error {
	if ev.SessionID == "" {
		return fmt.Errorf("session_id must not be empty")
	}
	if len(ev.Finished) > MaxFinished {
		return fmt.Errorf("finished exceeds limit of %d refs", MaxFinished)
	}
	for _, field := range []string{
		ev.SessionID,
		ev.Event,
		ev.Repo,
		ev.Dir,
		ev.Host,
		ev.Tool,
		ev.Notification,
		ev.Issue,
		ev.Agent,
	} {
		if len(field) > maxField {
			return fmt.Errorf("event field exceeds %d bytes", maxField)
		}
	}
	for _, ref := range ev.Finished {
		if len(ref) > maxField {
			return fmt.Errorf("finished ref exceeds %d bytes", maxField)
		}
	}
	return nil
}

func (r *Registry) getOrCreate(id string, now time.Time) *Session {
	if s, ok := r.sessions[id]; ok {
		return s
	}
	if len(r.sessions) >= maxSessions {
		r.evictOldest()
	}
	s := &Session{
		ID:      id,
		State:   Idle,
		Started: now,
	}
	r.sessions[id] = s
	return s
}

func updateIssue(s *Session, ev Event) {
	if ev.IssueDone {
		if s.Issue != "" && matchesFinished(s.Issue, ev) {
			s.Issue = ""
		}
		return
	}
	if ev.Issue != "" {
		s.Issue = strings.ToUpper(ev.Issue)
	}
}

func matchesFinished(current string, ev Event) bool {
	if strings.EqualFold(ev.Issue, current) {
		return true
	}
	return slices.ContainsFunc(ev.Finished, func(ref string) bool {
		return strings.EqualFold(ref, current)
	})
}

func applyTransition(s *Session, ev Event) {
	switch ev.Event {
	case "UserPromptSubmit":
		s.State = Working
	case "PreToolUse":
		s.Tool = ev.Tool
		if requiresUserInput(ev.Tool) {
			s.State = Waiting
		} else {
			s.State = Working
		}
	case "PostToolUse":
		s.Tool = cmp.Or(ev.Tool, s.Tool)
		s.State = Working
	case "Notification":
		switch ev.Notification {
		case "idle_prompt":
			s.State = Idle
		case "permission_prompt", "elicitation_dialog":
			s.State = Waiting
		}
	case "Stop":
		s.State = Idle
	}
}

func requiresUserInput(tool string) bool {
	return tool == "AskUserQuestion" || tool == "ExitPlanMode"
}

func statePriority(state string) int {
	if state == Waiting {
		return 0
	}
	return 1
}

// pruneExpired removes sessions that have been quiet past their retention
// window. r.mu must be held.
func (r *Registry) pruneExpired(now time.Time) {
	for id, s := range r.sessions {
		ttl := forgetAfter
		if s.Agent == Antigravity && s.State == Idle {
			ttl = forgetIdleAntigravity
		}
		if now.Sub(s.Seen) > ttl {
			delete(r.sessions, id)
		}
	}
}

// evictOldest removes the least recently seen session. r.mu must be held.
func (r *Registry) evictOldest() {
	var oldest *Session
	for _, s := range r.sessions {
		if oldest == nil || s.Seen.Before(oldest.Seen) || (s.Seen.Equal(oldest.Seen) && s.ID < oldest.ID) {
			oldest = s
		}
	}
	if oldest != nil {
		delete(r.sessions, oldest.ID)
	}
}
