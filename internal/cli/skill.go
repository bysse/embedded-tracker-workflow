package cli

import (
	"embed"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed skill
var skillFS embed.FS

// skillNames lists the skills each agent's plugin carries, one per embedded
// directory skill/NAME, in name order. Each FILE.tmpl in it is rendered to
// PLUGIN/skills/NAME/FILE, with SKILL.md as the entry point.
var skillNames = func() []string {
	entries, err := fs.ReadDir(skillFS, "skill")
	if err != nil {
		panic(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}()

// skillFiles lists the files of skill name as installed, e.g. "SKILL.md".
func skillFiles(name string) ([]string, error) {
	tmpls, err := fs.Glob(skillFS, path.Join("skill", name, "*.tmpl"))
	var out []string
	for _, t := range tmpls {
		out = append(out, strings.TrimSuffix(path.Base(t), ".tmpl"))
	}
	return out, err
}

// renderSkillFile renders file of skill name for plugin p.
func renderSkillFile(p agentPlugin, name, file string) (string, error) {
	tmpl, err := template.New(file+".tmpl").Option("missingkey=error").
		ParseFS(skillFS, path.Join("skill", name, file+".tmpl"))
	if err != nil {
		return "", err
	}
	// Low and Quick are how a skill asks for a cheaper subagent: lower
	// effort, or a smaller model for lookups.
	// Slash is what starts a skill: Claude Code prefixes a plugin's skills
	// with its name, Antigravity uses "/", and Codex uses "$".
	low, quick, slash := "`effort: \"low\"`", "`model: \"haiku\"`", "/et:"
	switch p.agent {
	case "antigravity":
		low, quick, slash = "`model: \"flash\"`", "`model: \"flash_lite\"`", "/"
	case "codex":
		low, quick, slash = "a smaller/faster model", "a lightweight, fast model", "$"
	}
	var b strings.Builder
	err = tmpl.Execute(&b, map[string]string{
		"Agent":  p.agent,
		"Bin":    tildePath(p.bin()),
		"Dir":    tildePath(filepath.Join(p.skillsDir(), name)),
		"Skills": tildePath(p.skillsDir()),
		"Slash":  slash,
		"Usage":  clientUsage,
		"Low":    low,
		"Quick":  quick,
	})
	return b.String(), err
}

// writeSkills renders every skill's files into p's skills directory.
func writeSkills(p agentPlugin) error {
	for _, name := range skillNames {
		files, err := skillFiles(name)
		if err != nil {
			return err
		}
		for _, f := range files {
			s, err := renderSkillFile(p, name, f)
			if err != nil {
				return err
			}
			if err := writeFileAtomic(filepath.Join(p.skillsDir(), name, f), []byte(s), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// tildePath writes paths under $HOME as ~/... (and $HOME itself as ~), so
// the skill reads the same on the host and in a sandbox (where HOME differs).
func tildePath(p string) string {
	rel, err := filepath.Rel(homeDir(), p)
	switch {
	case err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)):
		return p
	case rel == ".":
		return "~"
	}
	return "~/" + filepath.ToSlash(rel)
}
