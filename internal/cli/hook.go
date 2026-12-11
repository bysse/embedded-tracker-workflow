package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/client"
	"github.com/erikbystrom/embedded-tracker-workflow/internal/sessions"
)

const hookTimeout = time.Second

// hook implements `et __hook [antigravity]`, reporting agent lifecycle events
// to the tracker unless ET_SESSION_REPORT=off. It always exits 0 so hook
// execution never blocks an agent session.
func (e *env) hook(args []string) {
	agy := len(args) > 0 && args[0] == "antigravity"
	if agy {
		defer fmt.Fprintln(e.stdout, "{}")
	}
	if os.Getenv("ET_SESSION_REPORT") == "off" {
		return
	}
	err := e.reportHook(agy)
	if err != nil && os.Getenv("ET_HOOK_DEBUG") != "" {
		fmt.Fprintln(e.stderr, "et __hook:", err)
	}
}

type hookInput struct {
	SessionID        string
	Cwd              string
	Event            string
	ToolName         string
	NotificationType string
	Command          string
	Agent            string
}

type claudeHook struct {
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	Event     string `json:"hook_event_name"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
	NotificationType string `json:"notification_type"`
}

type antigravityHook struct {
	ConversationID string `json:"conversationId"`
	Cwd            string `json:"cwd"`
	Event          string `json:"hookEventName"`
	ToolCall       struct {
		Name string `json:"name"`
		Args struct {
			CommandLine string `json:"CommandLine"`
		} `json:"args"`
	} `json:"toolCall"`
}

// antigravityEvents maps Antigravity hook events to Claude Code event names.
var antigravityEvents = map[string]string{
	"SessionStart":  "SessionStart",
	"PreInvocation": "UserPromptSubmit",
	"PostToolUse":   "PostToolUse",
	"Stop":          "Stop",
}

func readHookInput(r io.Reader, agy bool) (hookInput, error) {
	dec := json.NewDecoder(io.LimitReader(r, 4<<20))
	if agy {
		var h antigravityHook
		if err := dec.Decode(&h); err != nil {
			return hookInput{}, err
		}
		in := hookInput{
			SessionID: h.ConversationID,
			Cwd:       h.Cwd,
			Event:     antigravityEvents[h.Event],
			ToolName:  h.ToolCall.Name,
			Agent:     sessions.Antigravity,
		}
		if in.Event == "" {
			return hookInput{}, fmt.Errorf("unexpected event %q", h.Event)
		}
		if h.ToolCall.Name == "run_command" {
			in.Command = h.ToolCall.Args.CommandLine
		}
		return in, nil
	}
	var h claudeHook
	if err := dec.Decode(&h); err != nil {
		return hookInput{}, err
	}
	in := hookInput{
		SessionID:        h.SessionID,
		Cwd:              h.Cwd,
		Event:            h.Event,
		ToolName:         h.ToolName,
		NotificationType: h.NotificationType,
	}
	if h.Event == "PreToolUse" && h.ToolName == "Bash" {
		in.Command = h.ToolInput.Command
	}
	return in, nil
}

func (e *env) reportHook(agy bool) error {
	in, err := readHookInput(e.stdin, agy)
	if err != nil {
		return fmt.Errorf("reading the hook input: %w", err)
	}
	ev := hookEvent(in)
	ctx, cancel := context.WithTimeout(e.ctx, hookTimeout)
	defer cancel()

	var urls []string
	if u := os.Getenv("TRACKER_URL"); u != "" {
		urls = []string{u}
	} else {
		urls = candidateURLs()
	}
	for _, u := range urls {
		c := client.New(u)
		c.HTTP.Timeout = hookTimeout / 4
		if err = c.RecordSessionEvent(ctx, ev); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func hookEvent(in hookInput) sessions.Event {
	ev := sessions.Event{
		SessionID:    in.SessionID,
		Event:        in.Event,
		Tool:         in.ToolName,
		Notification: in.NotificationType,
		Agent:        in.Agent,
	}
	if in.Cwd != "" {
		ev.Dir = filepath.Base(in.Cwd)
		ev.Repo = repoName(in.Cwd)
	}
	ev.Host, _ = os.Hostname()
	refs, done := etIssue(in.Command)
	if len(refs) > 0 {
		ev.Issue, ev.IssueDone = refs[len(refs)-1], done
		if done && len(refs) > 1 {
			ev.Finished = refs[max(0, len(refs)-sessions.MaxFinished):]
		}
	}
	return ev
}

var etCommand = regexp.MustCompile(
	`(?:^|[\s;&|(/])(?:et|\$\{?[A-Za-z_]\w*\}?)\s+(?:(?:issues?|i)\s+(start|reopen|review|done|close)\s+([^;&|()\n]*)|(?:comment|c)\s+([A-Za-z][A-Za-z0-9]*-\d+)\b)`)

var finishValueFlags = []string{"--commit", "--where", "-a", "--author"}

var shellWord = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|[^\s"'])+`)

var refWord = regexp.MustCompile(`^["']?([A-Za-z][A-Za-z0-9]*-\d+)["']?$`)

func etIssue(cmd string) (refs []string, done bool) {
	ms := etCommand.FindAllStringSubmatch(cmd, -1)
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		if m[3] != "" {
			return []string{strings.ToUpper(m[3])}, false
		}
		ws := shellWord.FindAllString(m[2], -1)
		for j, w := range ws {
			if j > 0 && slices.Contains(finishValueFlags, ws[j-1]) {
				continue
			}
			if r := refWord.FindStringSubmatch(w); r != nil {
				refs = append(refs, strings.ToUpper(r[1]))
			}
		}
		if len(refs) > 0 {
			return refs, m[1] == "review" || m[1] == "done" || m[1] == "close"
		}
	}
	return nil, false
}

// repoName determines the repository name for dir by inspecting .git metadata
// without invoking git, returning "" if dir is not inside a git repository.
func repoName(dir string) string {
	for d := dir; ; {
		dotGit := filepath.Join(d, ".git")
		if fi, err := os.Stat(dotGit); err == nil {
			gitDir := dotGit
			if !fi.IsDir() {
				b, err := os.ReadFile(dotGit)
				if err != nil {
					return ""
				}
				gitDir = relTo(d, strings.TrimSpace(strings.TrimPrefix(string(b), "gitdir:")))
			}
			common := gitDir
			if b, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
				common = relTo(gitDir, strings.TrimSpace(string(b)))
			}
			if u := originURL(filepath.Join(common, "config")); u != "" {
				u = strings.TrimRight(u, "/")
				return strings.TrimSuffix(u[strings.LastIndexAny(u, "/:")+1:], ".git")
			}
			return filepath.Base(filepath.Dir(common))
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

func relTo(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

func originURL(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			in = strings.EqualFold(strings.Join(strings.Fields(line), " "), `[remote "origin"]`)
			continue
		}
		if k, v, ok := strings.Cut(line, "="); in && ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
