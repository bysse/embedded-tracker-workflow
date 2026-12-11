package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/client"
	"github.com/erikbystrom/embedded-tracker-workflow/internal/sessions"
)

func TestEtIssue(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		refs string
		done bool
	}{
		{"et i start ET-12", "ET-12", false},
		{"~/.claude/skills/et/bin/et issue start et-3", "ET-3", false},
		{`et c ET-4 "found it" -a claude`, "ET-4", false},
		{`et c ET-4 "see ET-5"`, "ET-4", false},
		{"cd x && et comment ET-4 - <<'EOF'", "ET-4", false},
		{"et c ET-4 done && et i done ET-4", "ET-4", true},
		{"et issues close AB-1", "AB-1", true},
		{`ET=~/.claude/skills/et/bin/et; $ET c ET-119 "x" && $ET i done ET-119`, "ET-119", true},
		{"${ET} i start ET-124", "ET-124", false},
		{"et i reopen AB-1", "AB-1", false},
		{"et i review ET-7", "ET-7", true},
		{"et i done ET-1 ET-2 --commit HEAD", "ET-1 ET-2", true},
		{`$ET i review --where "x" -a claude ET-1 'et-2' && echo ok`, "ET-1 ET-2", true},
		{"et i done --where ET-9 ET-1", "ET-1", true},
		{`et i done ET-1 --where "fixed in ET-2 too"`, "ET-1", true},
		{`et i done --where 'see ET-2' -a "ET-3 bot" ET-1`, "ET-1", true},
		{"et i start ET-1 ET-2; et i show ET-3", "ET-1 ET-2", false},
		{"et i start ET-1; et i start --help", "ET-1", false},
		{"et i show ET-12", "", false},
		{"et adr show ET-ADR-3", "", false},
		{"pet i start ET-1", "", false},
		{"git commit -m 'ET-12'", "", false},
	} {
		refs, done := etIssue(c.cmd)
		if got := strings.Join(refs, " "); got != c.refs || done != c.done {
			t.Errorf("etIssue(%q) = %q, %v; want %q, %v", c.cmd, got, done, c.refs, c.done)
		}
	}
}

func TestHookEventIssue(t *testing.T) {
	for _, c := range []struct {
		cmd      string
		issue    string
		done     bool
		finished []string
	}{
		{"et i start ET-1 ET-2", "ET-2", false, nil},
		{"et i review ET-1", "ET-1", true, nil},
		{"et i done ET-1 ET-2 --commit HEAD", "ET-2", true, []string{"ET-1", "ET-2"}},
	} {
		ev := hookEvent(hookInput{SessionID: "s", Event: "PreToolUse", ToolName: "Bash", Command: c.cmd})
		if ev.Issue != c.issue || ev.IssueDone != c.done || !slices.Equal(ev.Finished, c.finished) {
			t.Errorf("hookEvent(%q): issue %q, done %v, finished %v; want %q, %v, %v", c.cmd, ev.Issue, ev.IssueDone, ev.Finished, c.issue, c.done, c.finished)
		}
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRepoName(t *testing.T) {
	root := t.TempDir()
	origin := func(url string) string {
		return "[core]\n\tbare = false\n[remote \"upstream\"]\n\turl = x/wrong.git\n[remote \"origin\"]\n\turl = " + url + "\n"
	}
	writeFile(t, filepath.Join(root, "main", ".git", "config"), origin("git@github.com:org/embedded-tracker.git"))
	sub := filepath.Join(root, "main", "internal", "cli")
	_ = os.MkdirAll(sub, 0o755)
	wtGit := filepath.Join(root, "main", ".git", "worktrees", "wt")
	writeFile(t, filepath.Join(wtGit, "commondir"), "../..\n")
	writeFile(t, filepath.Join(root, "wt", ".git"), "gitdir: "+wtGit+"\n")
	writeFile(t, filepath.Join(root, "local", ".git", "config"), "[core]\n")
	writeFile(t, filepath.Join(root, "web", ".git", "config"), origin("https://example.com/a/site/"))

	for dir, want := range map[string]string{
		sub:                          "embedded-tracker",
		filepath.Join(root, "wt"):    "embedded-tracker",
		filepath.Join(root, "local"): "local",
		filepath.Join(root, "web"):   "site",
		root:                         "",
	} {
		if got := repoName(dir); got != want {
			t.Errorf("repoName(%s) = %q, want %q", dir, got, want)
		}
	}
}

func TestHook(t *testing.T) {
	startTestServer(t)
	runCLI(t, "", "p", "add", "PR", "proj")
	runCLI(t, "", "i", "add", "PR", "t")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "config"), "[remote \"origin\"]\n\turl = git@h:o/proj.git\n")
	in := `{"session_id":"s1","cwd":"` + dir + `","hook_event_name":"PreToolUse","tool_name":"Bash",` +
		`"tool_input":{"command":"et i start PR-1"},"prompt":"secret","transcript_path":"/x"}`
	if code, out, errOut := runCLI(t, in, "__hook"); code != 0 || out != "" || errOut != "" {
		t.Fatalf("__hook: exit %d, stdout %q, stderr %q; want 0 and no output", code, out, errOut)
	}
	ss, _, err := client.New(os.Getenv("TRACKER_URL")).ListSessions(context.Background(), "")
	if err != nil || len(ss) != 1 {
		t.Fatalf("sessions: %v %+v", err, ss)
	}
	if s := ss[0]; s.ID != "s1" || s.Repo != "proj" || s.Issue != "PR-1" || s.Tool != "Bash" || s.State != "working" {
		t.Errorf("session %+v", s)
	}

	for name, in := range map[string]string{"bad input": "not json", "no tracker": in} {
		if name == "no tracker" {
			t.Setenv("TRACKER_URL", "http://127.0.0.1:1")
		}
		if code, out, errOut := runCLI(t, in, "__hook"); code != 0 || out != "" || errOut != "" {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want 0 and no output", name, code, out, errOut)
		}
	}
}

func TestReadHookInput(t *testing.T) {
	for _, c := range []struct {
		agy  bool
		in   string
		want hookInput
	}{
		{false, `{"session_id":"s","cwd":"/w","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"et i start ET-1"}}`,
			hookInput{SessionID: "s", Cwd: "/w", Event: "PreToolUse", ToolName: "Bash", Command: "et i start ET-1"}},
		{false, `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"et i start ET-1"}}`,
			hookInput{SessionID: "s", Event: "PostToolUse", ToolName: "Bash"}},
		{false, `{"session_id":"s","hook_event_name":"Notification","notification_type":"idle_prompt"}`,
			hookInput{SessionID: "s", Event: "Notification", NotificationType: "idle_prompt"}},
		{true, `{"conversationId":"c","cwd":"/w","hookEventName":"PostToolUse","toolCall":{"name":"run_command","args":{"CommandLine":"et i done ET-2"}}}`,
			hookInput{SessionID: "c", Cwd: "/w", Event: "PostToolUse", ToolName: "run_command", Command: "et i done ET-2", Agent: sessions.Antigravity}},
		{true, `{"conversationId":"c","hookEventName":"PreInvocation","invocationNum":3}`,
			hookInput{SessionID: "c", Event: "UserPromptSubmit", Agent: sessions.Antigravity}},
		{true, `{"conversationId":"c","hookEventName":"Stop","terminationReason":"NO_TOOL_CALL"}`,
			hookInput{SessionID: "c", Event: "Stop", Agent: sessions.Antigravity}},
	} {
		got, err := readHookInput(strings.NewReader(c.in), c.agy)
		if err != nil || got != c.want {
			t.Errorf("readHookInput(%s) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	if _, err := readHookInput(strings.NewReader(`{"conversationId":"c","hookEventName":"PreToolUse"}`), true); err == nil {
		t.Error("an unmapped Antigravity event was accepted")
	}
}

func TestHookAntigravityOutput(t *testing.T) {
	t.Setenv("TRACKER_URL", "unix:///nonexistent.sock")
	for _, c := range []struct {
		args []string
		want string
	}{{nil, ""}, {[]string{"antigravity"}, "{}\n"}} {
		var out strings.Builder
		e := &env{stdin: strings.NewReader("not json"), stdout: &out, stderr: io.Discard, ctx: context.Background()}
		e.hook(c.args)
		if out.String() != c.want {
			t.Errorf("hook(%q) printed %q, want %q", c.args, out.String(), c.want)
		}
	}
}
