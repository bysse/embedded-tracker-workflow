package cli

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// pluginFS holds each agent's plugin files besides the skills, under
// plugin/AGENT: a manifest, and hooks that run the plugin's own copy of et.
//
//go:embed all:plugin
var pluginFS embed.FS

// agentPlugin is et's plugin for one agent, in directory root: the files
// under plugin/AGENT, the skills in skillsDir() and a copy of et in
// root/bin/et. A copy, not a symlink, so it still resolves where only the
// plugin's directory is mounted (a sandbox); et is static, so it runs there.
type agentPlugin struct {
	agent      string // "claude", "antigravity", or "codex"
	root       string
	manifest   string // the manifest, relative to root
	flatSkills bool   // skills live directly in filepath.Dir(root) instead of root/skills
}

// claudePlugin lives in the skills directory, where Claude Code loads it in
// place as et@skills-dir and the sandbox's read-only mount of the skills
// directory brings it along.
func claudePlugin() agentPlugin {
	return agentPlugin{agent: "claude", root: filepath.Join(defaultSkillsDir(), "et"), manifest: ".claude-plugin/plugin.json"}
}

func antigravityPlugin() agentPlugin {
	return agentPlugin{agent: "antigravity", root: filepath.Join(homeDir(), ".gemini", "config", "plugins", "et"), manifest: "plugin.json"}
}

// codexPlugin places skills directly under ~/.codex/skills/<name> (where Codex
// discovers user skills), with et's binary and ownership manifest inside
// ~/.codex/skills/et.
func codexPlugin() agentPlugin {
	return agentPlugin{
		agent:      "codex",
		root:       filepath.Join(homeDir(), ".codex", "skills", "et"),
		manifest:   "plugin.json",
		flatSkills: true,
	}
}

func defaultSkillsDir() string { return filepath.Join(homeDir(), ".claude", "skills") }

func (p agentPlugin) skillsDir() string {
	if p.flatSkills {
		return filepath.Dir(p.root)
	}
	return filepath.Join(p.root, "skills")
}
func (p agentPlugin) bin() string { return filepath.Join(p.root, "bin", "et") }

func (p agentPlugin) installed() bool { return fileExists(filepath.Join(p.root, p.manifest)) }

// install writes the plugin with a copy of the et binary at src. Skills and
// rules are rewritten whole, so files a newer et dropped don't linger.
func (e *env) pluginInstall(p agentPlugin, src string) error {
	if !sameFile(src, p.bin()) {
		if err := copyFile(src, p.bin(), 0o755); err != nil {
			return err
		}
	}
	dir := "plugin/" + p.agent
	err := fs.WalkDir(pluginFS, dir, func(f string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := pluginFS.ReadFile(f)
		if err == nil && path.Base(f) == "plugin.json" {
			b, err = stampVersion(b)
		}
		if err != nil {
			return err
		}
		return writeFileAtomic(filepath.Join(p.root, filepath.FromSlash(strings.TrimPrefix(f, dir+"/"))), b, 0o644)
	})
	if err != nil {
		return err
	}
	if p.flatSkills {
		if err := p.cleanFlatSkills(); err != nil {
			return err
		}
	} else {
		rules := filepath.Join(p.root, "rules")
		for _, d := range []string{p.skillsDir(), rules} {
			if err := os.RemoveAll(d); err != nil {
				return err
			}
		}
		// Antigravity loads a plugin's rules into every session; Claude Code has
		// no such thing, so its instructions go in CLAUDE.md instead.
		if p.agent == "antigravity" {
			if err := writeFileAtomic(filepath.Join(rules, "AGENTS.md"), []byte(claudeMDSnippet), 0o644); err != nil {
				return err
			}
		}
	}
	if err := writeSkills(p); err != nil {
		return err
	}
	if p.flatSkills {
		fmt.Fprintf(e.stdout, "installed the et skills (%s) in %s\n", strings.Join(skillNames, ", "), p.skillsDir())
	} else {
		fmt.Fprintf(e.stdout, "installed the et plugin (skills %s) in %s\n", strings.Join(skillNames, ", "), p.root)
	}
	return nil
}

// cleanFlatSkills removes only et's skill directories under a shared skills
// directory so unrelated user skills stay untouched, while preserving bin/et
// and the ownership manifest inside p.root.
func (p agentPlugin) cleanFlatSkills() error {
	for _, name := range skillNames {
		dir := filepath.Join(p.skillsDir(), name)
		if dir != p.root {
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, ent := range entries {
			if ent.Name() == "bin" || ent.Name() == p.manifest {
				continue
			}
			if err := os.RemoveAll(filepath.Join(dir, ent.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// pluginUninstall removes the plugin, but only if its manifest says it is
// et's.
func (e *env) pluginUninstall(p agentPlugin) error {
	b, err := os.ReadFile(filepath.Join(p.root, p.manifest))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var m struct {
		Name   string
		Author struct{ Name string }
	}
	if json.Unmarshal(b, &m) != nil || m.Name != "et" || m.Author.Name != "embedded-tracker" {
		return fmt.Errorf("%s isn't et's plugin; leaving it alone", p.root)
	}
	if p.flatSkills {
		for _, name := range skillNames {
			if err := os.RemoveAll(filepath.Join(p.skillsDir(), name)); err != nil {
				return err
			}
		}
		fmt.Fprintf(e.stdout, "removed the et skills from %s\n", p.skillsDir())
		return nil
	}
	if err := os.RemoveAll(p.root); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "removed the et plugin from %s\n", p.root)
	return nil
}

// legacyClaude is what ets before the plugin installed in the skills
// directory: loose skills, the et-session plugin, and the et skill's own
// files in what is now the plugin's root.
var legacyClaude = []string{
	"et-cleanup", "et-dispatch", "et-grill", "et-groom", "et-session",
	"et/SKILL.md", "et/writing-adrs.md", "et/writing-issues.md",
}

// legacyClaudeInstalled reports whether an old et's skills are there.
func legacyClaudeInstalled() bool {
	return fileExists(filepath.Join(defaultSkillsDir(), "et", "SKILL.md"))
}

// removeLegacyClaude deletes the old layout. Without a plugin manifest,
// what's left of et/ (its bin) is the old et skill's too.
func (e *env) removeLegacyClaude() error {
	dir := defaultSkillsDir()
	legacy := legacyClaudeInstalled()
	for _, name := range legacyClaude {
		if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	if legacy && !claudePlugin().installed() {
		if err := os.RemoveAll(filepath.Join(dir, "et")); err != nil {
			return err
		}
	}
	if legacy {
		fmt.Fprintf(e.stdout, "removed the old et skills and et-session plugin from %s\n", dir)
	}
	return nil
}
