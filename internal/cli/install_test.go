package cli

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A re-run keeps the saved settings and changes only the flags given.
func TestInstallConfigMerge(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	parseInto := func(args ...string) (*serviceOpts, *flagValues) {
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		o := &serviceOpts{}
		fv := o.bindFlags(fs, installFlags(""))
		if _, err := parse(fs, args); err != nil {
			t.Fatal(err)
		}
		return o, fv
	}

	// A file saved before --sandbox-bin was kept means the default launcher.
	writeFile(t, installConfigPath(), `{"prefix": "/old", "addr": "127.0.0.1:1"}`)
	if cfg, err := loadInstallConfig(); err != nil || cfg.Prefix != "/old" || cfg.sandboxBin() != "sandbox" {
		t.Fatalf("old file: %+v, %v", cfg, err)
	}
	if err := os.Remove(installConfigPath()); err != nil {
		t.Fatal(err)
	}

	cfg, err := loadInstallConfig()
	if err != nil || cfg.Prefix != defaultPrefix() || cfg.Addr != defaultAddr || cfg.sandboxBin() != "sandbox" {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	o, fv := parseInto("--addr", "", "--allow", "10.0.0.0/8", "-p", "/opt", "--prune-days", "30", "--update-check", "6h", "--sandbox-bin", "mybox")
	cfg.merge(o, fv)
	if err := cfg.save(); err != nil {
		t.Fatal(err)
	}

	cfg, err = loadInstallConfig()
	if err != nil {
		t.Fatal(err)
	}
	o, fv = parseInto("--db", "/data/t.db")
	cfg.merge(o, fv)
	want := installConfig{Prefix: "/opt", Addr: "", DB: "/data/t.db", Allow: []string{"10.0.0.0/8"}, PruneDays: "30", UpdateCheck: "6h", SandboxBin: "mybox"}
	if cfg.Prefix != want.Prefix || cfg.Addr != want.Addr || cfg.DB != want.DB || !slices.Equal(cfg.Allow, want.Allow) ||
		cfg.PruneDays != want.PruneDays || cfg.UpdateCheck != want.UpdateCheck || cfg.SandboxBin != want.SandboxBin {
		t.Errorf("merged %+v, want %+v", cfg, want)
	}
}

// `et install agents` installs for each agent found, refreshes only what's
// installed when another target runs, and `et uninstall agents` removes it.
func TestInstallAgents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("PATH", "")
	src := filepath.Join(home, "et-src")
	writeFile(t, src, "binary")
	var out strings.Builder
	e := &env{stdout: &out, stderr: &out}

	claudeSkill := filepath.Join(home, ".claude", "skills", "et", ".claude-plugin", "plugin.json")
	plugin := filepath.Join(home, ".gemini", "config", "plugins", "et", "plugin.json")
	codexManifest := filepath.Join(home, ".codex", "skills", "et", "plugin.json")

	// Nothing found: nothing written.
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if fileExists(claudeSkill) || fileExists(plugin) || fileExists(codexManifest) || !strings.Contains(out.String(), "no agent found") {
		t.Errorf("installed with no agent:\n%s", out.String())
	}

	// Only Claude Code is here.
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if !fileExists(claudeSkill) || fileExists(plugin) || fileExists(codexManifest) {
		t.Fatalf("want only the Claude skills:\n%s", out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md")); !strings.Contains(string(b), claudeMDBegin) {
		t.Error("no CLAUDE.md instructions")
	}

	// Antigravity and Codex appear, but a refresh only updates what's installed.
	os.MkdirAll(filepath.Join(home, ".gemini"), 0o755)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	writeFile(t, src, "binary 2")
	if err := e.installAgents(src, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "skills", "et", "bin", "et")); string(b) != "binary 2" || fileExists(plugin) || fileExists(codexManifest) {
		t.Errorf("refresh: Claude's et = %q, Antigravity installed = %v, Codex installed = %v", b, fileExists(plugin), fileExists(codexManifest))
	}
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if !fileExists(plugin) {
		t.Error("Antigravity not installed once found")
	}
	if !fileExists(codexManifest) {
		t.Error("Codex not installed once found")
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "AGENTS.md")); !strings.Contains(string(b), claudeMDBegin) {
		t.Error("no Codex AGENTS.md instructions")
	}

	if err := e.uninstall([]string{"agents"}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(home, ".claude", "skills", "et")) || fileExists(filepath.Dir(plugin)) || fileExists(filepath.Dir(codexManifest)) {
		t.Error("uninstall left skills or the plugin")
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md")); strings.Contains(string(b), "et:begin") {
		t.Errorf("uninstall left Claude instructions:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "AGENTS.md")); strings.Contains(string(b), "et:begin") {
		t.Errorf("uninstall left Codex instructions:\n%s", b)
	}
}

// Codex detection via PATH installs skills, binary, manifest, and AGENTS.md
// while preserving unrelated user skills and existing AGENTS.md content.
func TestInstallAgentsCodex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "codex"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(bin, "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	src := filepath.Join(home, "et-src")
	writeFile(t, src, "binary 1")
	unrelatedSkill := filepath.Join(home, ".codex", "skills", "custom", "SKILL.md")
	writeFile(t, unrelatedSkill, "# custom skill\n")
	agentsMD := filepath.Join(home, ".codex", "AGENTS.md")
	writeFile(t, agentsMD, "# User instructions\n\nKeep me.\n")

	var out strings.Builder
	e := &env{stdout: &out, stderr: &out}
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}

	for _, name := range skillNames {
		if !fileExists(filepath.Join(home, ".codex", "skills", name, "SKILL.md")) {
			t.Errorf("missing Codex skill %s/SKILL.md", name)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "skills", "et", "bin", "et")); string(b) != "binary 1" {
		t.Errorf("codex bin/et = %q", b)
	}
	if !fileExists(filepath.Join(home, ".codex", "skills", "et", "plugin.json")) {
		t.Error("missing Codex plugin.json")
	}
	if b, _ := os.ReadFile(unrelatedSkill); string(b) != "# custom skill\n" {
		t.Errorf("unrelated skill modified: %q", b)
	}
	if b, _ := os.ReadFile(agentsMD); !strings.HasPrefix(string(b), "# User instructions\n\nKeep me.\n\n"+claudeMDBegin) {
		t.Errorf("unexpected AGENTS.md:\n%s", b)
	}

	// Idempotent re-install updates binary, drops stale skill files, keeps
	// unrelated skills and a single instructions block.
	writeFile(t, src, "binary 2")
	writeFile(t, filepath.Join(home, ".codex", "skills", "dispatch", "stale.md"), "stale")
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "skills", "et", "bin", "et")); string(b) != "binary 2" {
		t.Errorf("reinstalled codex bin/et = %q", b)
	}
	if fileExists(filepath.Join(home, ".codex", "skills", "dispatch", "stale.md")) {
		t.Error("reinstall kept stale file inside dispatch skill")
	}
	if b, _ := os.ReadFile(unrelatedSkill); string(b) != "# custom skill\n" {
		t.Errorf("reinstall touched unrelated skill: %q", b)
	}
	if b, _ := os.ReadFile(agentsMD); strings.Count(string(b), "et:begin") != 1 {
		t.Errorf("reinstall duplicated instructions block:\n%s", b)
	}

	if err := e.uninstall([]string{"agents"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range skillNames {
		if fileExists(filepath.Join(home, ".codex", "skills", name)) {
			t.Errorf("uninstall left Codex skill %s", name)
		}
	}
	if !fileExists(unrelatedSkill) {
		t.Error("uninstall removed unrelated user skill")
	}
	if b, _ := os.ReadFile(agentsMD); string(b) != "# User instructions\n\nKeep me.\n" {
		t.Errorf("uninstall damaged AGENTS.md:\n%s", b)
	}
}

// A block written by an older et, with other text after et:begin, is
// still found and replaced.
func TestClaudeMDOldMarker(t *testing.T) {
	old := "# Mine\n\n<!-- et:begin - managed by 'et claude-md install'; edits are overwritten -->\nold\n" + claudeMDEnd + "\n"
	out, found, err := upsertBlock(old, claudeMDBegin+"\nnew\n"+claudeMDEnd+"\n")
	if err != nil || !found || strings.Contains(out, "old") || strings.Count(out, "et:begin") != 1 {
		t.Errorf("upsert over an old marker: found=%v err=%v\n%s", found, err, out)
	}
}

func TestInstallTarget(t *testing.T) {
	for _, args := range [][]string{{"install", "bogus"}, {"uninstall", "bogus"}} {
		code, _, stderr := runCLI(t, "", args...)
		if code != 2 || !strings.Contains(stderr, `unknown subcommand "bogus"`) {
			t.Errorf("%q: exit %d\n%s", args, code, stderr)
		}
	}
}
