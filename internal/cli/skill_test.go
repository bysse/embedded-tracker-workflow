package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// tempHome points HOME at a fresh directory, where the plugins go.
func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	return home
}

func TestRenderSkill(t *testing.T) {
	tempHome(t)
	s, err := renderSkillFile(claudePlugin(), "et", "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "---\nname: et\n") {
		t.Errorf("missing frontmatter:\n%s", s[:min(len(s), 200)])
	}
	// The path sandboxes rely on, from before the plugin.
	if !strings.Contains(s, "`~/.claude/skills/et/bin/et`") {
		t.Error("binary path not written relative to ~")
	}
	for _, line := range strings.Split(clientUsage, "\n") {
		if !strings.Contains(s, line) {
			t.Errorf("skill lacks usage line %q", line)
		}
	}
}

// Every skill renders for each agent, names itself, and only points at
// files its plugin installs. All but et start agents or file issues, so
// only the user may invoke them.
func TestSkills(t *testing.T) {
	tempHome(t)
	ref := regexp.MustCompile("`(~/[^`]+)`")
	claudeOnly := regexp.MustCompile(`AskUserQuestion|SendMessage|isolation:|effort:|\.claude/|haiku|-a claude|/et:`)
	antigravityOnly := regexp.MustCompile(`ask_question|send_message|\.gemini/|flash|-a antigravity`)
	codexOnly := regexp.MustCompile(`request_user_input|send_input|\.codex/|-a codex|\$dispatch|\$grill|\$cleanup|\$groom`)
	for _, p := range []agentPlugin{claudePlugin(), antigravityPlugin(), codexPlugin()} {
		installed := map[string]bool{tildePath(p.bin()): true}
		rendered := map[string]string{}
		for _, name := range skillNames {
			files, err := skillFiles(name)
			if err != nil || !slices.Contains(files, "SKILL.md") {
				t.Fatalf("%s: files %q, %v", name, files, err)
			}
			for _, f := range files {
				s, err := renderSkillFile(p, name, f)
				if err != nil {
					t.Fatalf("%s %s/%s: %v", p.agent, name, f, err)
				}
				installed[tildePath(filepath.Join(p.skillsDir(), name, f))] = true
				rendered[name+"/"+f] = s
			}
			s := rendered[name+"/SKILL.md"]
			if !strings.HasPrefix(s, "---\nname: "+name+"\n") {
				t.Errorf("%s %s: frontmatter:\n%s", p.agent, name, s[:min(len(s), 200)])
			}
			userOnly := strings.Contains(s, "\ndisable-model-invocation: true\n---\n")
			if userOnly == (name == "et") {
				t.Errorf("%s %s: disable-model-invocation = %v", p.agent, name, userOnly)
			}
		}
		for file, s := range rendered {
			for _, m := range ref.FindAllStringSubmatch(s, -1) {
				if !installed[m[1]] {
					t.Errorf("%s %s points at %s, which isn't installed", p.agent, file, m[1])
				}
			}
			if m := claudeOnly.FindString(s); p.agent != "claude" && m != "" {
				t.Errorf("%s %s mentions %q", p.agent, file, m)
			}
			if m := antigravityOnly.FindString(s); p.agent != "antigravity" && m != "" {
				t.Errorf("%s %s mentions %q", p.agent, file, m)
			}
			if m := codexOnly.FindString(s); p.agent != "codex" && m != "" {
				t.Errorf("%s %s mentions %q", p.agent, file, m)
			}
		}
		dir := tildePath(p.skillsDir())
		for file, want := range map[string]string{
			"dispatch/SKILL.md": "`" + dir + "/dispatch/review.md`",
			"groom/SKILL.md":    "bash " + dir + "/groom/triage.sh KEY",
			"et/SKILL.md":       "`" + dir + "/et/writing-adrs.md`",
			"grill/SKILL.md":    "`" + dir + "/et/writing-adrs.md`",
		} {
			if !strings.Contains(rendered[file], want) {
				t.Errorf("%s %s lacks %s", p.agent, file, want)
			}
		}
		slash := map[string]string{"claude": "`/et:dispatch`", "antigravity": "`/dispatch`", "codex": "`$dispatch`"}[p.agent]
		if !strings.Contains(rendered["grill/SKILL.md"], slash) {
			t.Errorf("%s grill doesn't name dispatch as %s", p.agent, slash)
		}
		// Subagent briefs read the project's doc settings through the et
		// skill's lookup rather than guessing where the glossary and ADRs live.
		for _, f := range []string{"dispatch/implement.md", "dispatch/review.md", "cleanup/review.md"} {
			if s := rendered[f]; !strings.Contains(s, "`et p show KEY`") || !strings.Contains(s, `"Read its settings"`) {
				t.Errorf("%s %s doesn't point at the et skill's doc-settings lookup", p.agent, f)
			}
		}
		// Skills that fan out name a cheaper model or a lower effort for
		// their subagents, so they don't all run as the session does.
		for _, f := range []string{"dispatch/SKILL.md", "cleanup/SKILL.md", "grill/SKILL.md", "groom/SKILL.md"} {
			s := rendered[f]
			hasTier := strings.Contains(s, "`model: \"") || strings.Contains(s, "`effort: \"")
			if p.agent == "codex" {
				hasTier = strings.Contains(s, "smaller/faster model") || strings.Contains(s, "lightweight, fast model")
			}
			if !hasTier {
				t.Errorf("%s %s names neither a model nor an effort for its subagents", p.agent, f)
			}
		}
		if !strings.Contains(rendered["et/SKILL.md"], "**Read its settings**") {
			t.Error("et lacks the \"Read its settings\" step the briefs point at")
		}
	}
}

func TestTildePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, c := range []struct{ in, want string }{
		{filepath.Join(home, "x"), "~/x"},
		{filepath.Join(home, "..foo", "x"), "~/..foo/x"},
		{home, "~"},
		{filepath.Join(filepath.Dir(home), "other"), filepath.Join(filepath.Dir(home), "other")},
	} {
		if got := tildePath(c.in); got != c.want {
			t.Errorf("tildePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Each agent's plugin holds a stamped manifest, every skill, and hooks that
// run its own copy of et; a reinstall drops stale skills, and uninstall
// removes only et's plugin.
func TestPluginInstall(t *testing.T) {
	home := tempHome(t)
	src := filepath.Join(home, "et-src")
	writeFile(t, src, "binary")
	e := &env{stdout: io.Discard}
	for _, p := range []agentPlugin{claudePlugin(), antigravityPlugin(), codexPlugin()} {
		if err := e.pluginInstall(p, src); err != nil {
			t.Fatal(err)
		}
		var manifest struct{ Name, Version string }
		if b, err := os.ReadFile(filepath.Join(p.root, p.manifest)); err != nil || json.Unmarshal(b, &manifest) != nil ||
			manifest.Name != "et" || manifest.Version != currentSemver() {
			t.Errorf("%s manifest: %v %+v", p.agent, err, manifest)
		}
		if p.agent != "codex" {
			for _, cmd := range hookCommands(t, p) {
				// Claude Code expands the root in the command; Antigravity runs
				// it from the root.
				cmd = strings.ReplaceAll(cmd, `"${CLAUDE_PLUGIN_ROOT}/`, `"`)
				bin := strings.Trim(strings.Fields(cmd)[0], `"`)
				if b, _ := os.ReadFile(filepath.Join(p.root, bin)); string(b) != "binary" || !strings.Contains(cmd, " __hook") {
					t.Errorf("%s hook %q doesn't run the plugin's et __hook", p.agent, cmd)
				}
			}
		}
		for _, name := range skillNames {
			files, _ := skillFiles(name)
			for _, f := range files {
				if !fileExists(filepath.Join(p.skillsDir(), name, f)) {
					t.Errorf("%s: %s/%s not installed", p.agent, name, f)
				}
			}
		}
		rules := filepath.Join(p.root, "rules", "AGENTS.md")
		if b, _ := os.ReadFile(rules); (p.agent == "antigravity") != (string(b) == claudeMDSnippet) {
			t.Errorf("%s rules/AGENTS.md:\n%s", p.agent, b)
		}

		if p.flatSkills {
			unrelated := filepath.Join(p.skillsDir(), "mine", "SKILL.md")
			staleInEt := filepath.Join(p.root, "stale.md")
			staleInGrill := filepath.Join(p.skillsDir(), "grill", "stale.md")
			writeFile(t, unrelated, "keep me")
			writeFile(t, staleInEt, "old")
			writeFile(t, staleInGrill, "old")
			if err := e.pluginInstall(p, src); err != nil {
				t.Fatal(err)
			}
			if !fileExists(unrelated) || fileExists(staleInEt) || fileExists(staleInGrill) {
				t.Errorf("%s reinstall: unrelated=%v staleInEt=%v staleInGrill=%v", p.agent,
					fileExists(unrelated), fileExists(staleInEt), fileExists(staleInGrill))
			}
			if err := e.pluginUninstall(p); err != nil {
				t.Fatal(err)
			}
			for _, name := range skillNames {
				if fileExists(filepath.Join(p.skillsDir(), name)) {
					t.Errorf("%s: uninstall left %s", p.agent, name)
				}
			}
			if !fileExists(unrelated) {
				t.Errorf("%s: uninstall removed unrelated user skill", p.agent)
			}
		} else {
			stale := filepath.Join(p.skillsDir(), "old", "SKILL.md")
			writeFile(t, stale, "old")
			if err := e.pluginInstall(p, src); err != nil {
				t.Fatal(err)
			}
			if fileExists(stale) {
				t.Errorf("%s: reinstall kept a stale skill", p.agent)
			}
			if err := e.pluginUninstall(p); err != nil || fileExists(p.root) {
				t.Errorf("%s: uninstall: %v, left %v", p.agent, err, fileExists(p.root))
			}
		}
		writeFile(t, filepath.Join(p.root, p.manifest), `{"name": "et"}`)
		if err := e.pluginUninstall(p); err == nil {
			t.Errorf("%s: uninstall removed a plugin that isn't et's", p.agent)
		}
		os.RemoveAll(p.root)
	}
}

// hookCommands returns the commands of p's hooks.
func hookCommands(t *testing.T, p agentPlugin) []string {
	t.Helper()
	type handler struct {
		Command string
		Hooks   []struct{ Command string }
	}
	var cmds []string
	add := func(hs []handler) {
		for _, h := range hs {
			if h.Command != "" {
				cmds = append(cmds, h.Command)
			}
			for _, x := range h.Hooks {
				cmds = append(cmds, x.Command)
			}
		}
	}
	if p.agent == "claude" {
		var f struct{ Hooks map[string][]handler }
		b, err := os.ReadFile(filepath.Join(p.root, "hooks", "hooks.json"))
		if err != nil || json.Unmarshal(b, &f) != nil {
			t.Fatalf("hooks.json: %v", err)
		}
		for _, hs := range f.Hooks {
			add(hs)
		}
		return cmds
	}
	var f map[string]map[string][]handler
	b, err := os.ReadFile(filepath.Join(p.root, "hooks.json"))
	if err != nil || json.Unmarshal(b, &f) != nil {
		t.Fatalf("hooks.json: %v", err)
	}
	for event, hs := range f["et"] {
		if _, ok := antigravityEvents[event]; !ok {
			t.Errorf("hooks %s, which __hook doesn't map", event)
		}
		add(hs)
	}
	return cmds
}

// Installing for Claude Code replaces an old et's loose skills and
// et-session plugin, keeping the user's own skills.
func TestClaudeLegacyMigration(t *testing.T) {
	home := tempHome(t)
	src := filepath.Join(home, "et-src")
	writeFile(t, src, "binary")
	skills := defaultSkillsDir()
	legacy := func() {
		for _, f := range []string{"et/SKILL.md", "et/writing-adrs.md", "et/bin/et", "et-grill/SKILL.md", "et-session/.claude-plugin/plugin.json"} {
			writeFile(t, filepath.Join(skills, f), "old")
		}
		writeFile(t, filepath.Join(skills, "mine", "SKILL.md"), "mine")
	}
	claude := agents[0]
	e := &env{stdout: io.Discard}

	legacy()
	if !claude.installed() {
		t.Error("an old install doesn't count as installed, so a refresh would skip it")
	}
	if err := claude.install(e, src); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"et/SKILL.md", "et/writing-adrs.md", "et-grill", "et-session"} {
		if fileExists(filepath.Join(skills, f)) {
			t.Errorf("install left the old %s", f)
		}
	}
	if !claudePlugin().installed() || !fileExists(filepath.Join(skills, "mine", "SKILL.md")) {
		t.Error("install didn't write the plugin, or removed the user's skill")
	}
	if b, _ := os.ReadFile(claudePlugin().bin()); string(b) != "binary" {
		t.Errorf("plugin's et = %q", b)
	}

	// An old install alone uninstalls completely too.
	os.RemoveAll(filepath.Join(skills, "et"))
	legacy()
	if err := claude.uninstall(e); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(skills, "et")) || fileExists(filepath.Join(skills, "et-grill")) || !fileExists(filepath.Join(skills, "mine")) {
		t.Error("uninstall of an old install left et's files or took the user's")
	}
}
