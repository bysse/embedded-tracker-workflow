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
	o, fv := parseInto("--addr", "", "--allow", "10.0.0.0/8", "-p", "/opt", "--prune-days", "30", "--sandbox-bin", "mybox")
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
	want := installConfig{Prefix: "/opt", Addr: "", DB: "/data/t.db", Allow: []string{"10.0.0.0/8"}, PruneDays: "30", SandboxBin: "mybox"}
	if cfg.Prefix != want.Prefix || cfg.Addr != want.Addr || cfg.DB != want.DB || !slices.Equal(cfg.Allow, want.Allow) ||
		cfg.PruneDays != want.PruneDays || cfg.SandboxBin != want.SandboxBin {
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

	// Nothing found: nothing written.
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if fileExists(claudeSkill) || fileExists(plugin) || !strings.Contains(out.String(), "no agent found") {
		t.Errorf("installed with no agent:\n%s", out.String())
	}

	// Only Claude Code is here.
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if !fileExists(claudeSkill) || fileExists(plugin) {
		t.Fatalf("want only the Claude skills:\n%s", out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md")); !strings.Contains(string(b), claudeMDBegin) {
		t.Error("no CLAUDE.md instructions")
	}

	// Antigravity appears, but a refresh only updates what's installed.
	os.MkdirAll(filepath.Join(home, ".gemini"), 0o755)
	writeFile(t, src, "binary 2")
	if err := e.installAgents(src, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "skills", "et", "bin", "et")); string(b) != "binary 2" || fileExists(plugin) {
		t.Errorf("refresh: Claude's et = %q, Antigravity installed = %v", b, fileExists(plugin))
	}
	if err := e.installAgents(src, true); err != nil {
		t.Fatal(err)
	}
	if !fileExists(plugin) {
		t.Error("Antigravity not installed once found")
	}

	if err := e.uninstall([]string{"agents"}); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(home, ".claude", "skills", "et")) || fileExists(filepath.Dir(plugin)) {
		t.Error("uninstall left skills or the plugin")
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md")); strings.Contains(string(b), "et:begin") {
		t.Errorf("uninstall left the instructions:\n%s", b)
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
