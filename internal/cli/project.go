package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/client"
	"github.com/erikbystrom/embedded-tracker-workflow/internal/store"
)

// projectSubs maps project subcommand aliases to canonical names.
var projectSubs = map[string]string{
	"ls": "ls", "list": "ls",
	"add": "add", "new": "add", "create": "add",
	"show": "show", "get": "show",
	"set": "set", "edit": "set", "update": "set",
	"rm": "rm", "delete": "rm",
}

// projectFlags returns the subcommand-specific flags for project.
func projectFlags(sub string) []flagSpec {
	switch projectSubs[sub] {
	case "add":
		return []flagSpec{
			{long: "description", short: "d", value: true, desc: "description"},
			{long: "kind", value: true, values: store.ProjectKinds, desc: "project kind"},
		}
	case "set":
		return []flagSpec{
			{long: "description", short: "d", value: true, desc: "new description"},
			{long: "name", short: "n", value: true, desc: "new name"},
			{long: "glossary", value: true, values: store.GlossaryModes, desc: "glossary mode"},
			{long: "adrs", value: true, values: store.ADRModes, desc: "ADR mode"},
			{long: "notes", value: true, desc: `repo conventions ("-" reads stdin)`},
			{long: "kind", value: true, values: store.ProjectKinds, desc: "new project kind"},
		}
	case "rm":
		return []flagSpec{
			{long: "force", short: "f", desc: "also delete its issues and ADRs"},
		}
	}
	return nil
}

func (e *env) project(args []string) error {
	if len(args) == 0 {
		return missingSub("project")
	}
	if isHelp(args[0]) {
		return helpErr("project")
	}
	sub, ok := projectSubs[args[0]]
	if !ok {
		return usageErr("project: unknown subcommand %q", args[0])
	}

	fs, cf := newFlagSet("project "+args[0], e.stderr)
	fv := addFlags(fs, projectFlags(sub))
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}

	// Validate arguments and flags before probing the server.
	var patch store.ProjectPatch
	switch sub {
	case "ls":
		if len(pos) != 0 {
			return usageErr("usage: et project ls")
		}
	case "add":
		if len(pos) < 1 || len(pos) > 2 {
			return usageErr(`usage: et project add KEY ["Name"] [-d DESCRIPTION] [--kind KIND]`)
		}
		if k := fv.str("kind"); k != "" {
			if err := store.CheckKind(k); err != nil {
				return usageErr("project add: %v", err)
			}
		}
	case "show":
		if len(pos) > 1 {
			return usageErr("usage: et project show [KEY]")
		}
	case "set":
		if len(pos) != 1 {
			return usageErr("usage: et project set KEY [--name N] [-d DESCRIPTION] [--glossary MODE] [--adrs MODE] [--notes NOTES] [--kind KIND]")
		}
		if n, ok := fv.given("name"); ok {
			patch.Name = &n
		}
		if d, ok := fv.given("description"); ok {
			patch.Description = &d
		}
		glossary, gset := fv.given("glossary")
		if gset {
			patch.Glossary = &glossary
		}
		adrs, aset := fv.given("adrs")
		if aset {
			patch.ADRs = &adrs
		}
		if err := store.CheckModes(glossary, adrs); err != nil {
			return usageErr("project set: %v", err)
		}
		if notes, ok := fv.given("notes"); ok {
			if notes, err = e.readArg(notes); err != nil {
				return err
			}
			patch.Notes = &notes
		}
		if k, ok := fv.given("kind"); ok {
			if err := store.CheckKind(k); err != nil {
				return usageErr("project set: %v", err)
			}
			patch.Kind = &k
		}
		if patch == (store.ProjectPatch{}) {
			return usageErr("project set: nothing to change (use --name, -d, --glossary, --adrs, --notes or --kind)")
		}
	case "rm":
		if len(pos) != 1 {
			return usageErr("usage: et project rm KEY [-f|--force]")
		}
	}

	c, err := cf.client(e.ctx)
	if err != nil {
		return err
	}
	switch sub {
	case "ls":
		ps, raw, err := c.ListProjects(e.ctx)
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		tw := e.table()
		fmt.Fprintln(tw, "KEY\tNAME\tDESCRIPTION")
		for _, p := range ps {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", p.Key, p.Name, oneLine(p.Description, 60))
		}
		return tw.Flush()

	case "add":
		in := store.Project{
			Key:         pos[0],
			Description: fv.str("description"),
			Kind:        fv.str("kind"),
		}
		if len(pos) == 2 {
			in.Name = pos[1]
		}
		p, raw, err := c.CreateProject(e.ctx, in)
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		fmt.Fprintf(e.stdout, "created project %s (%s)\n", p.Key, p.Name)
		return nil

	case "show":
		key, err := e.keyArg(c, pos, 1, "project show")
		if err != nil {
			return err
		}
		p, raw, err := c.GetProject(e.ctx, key)
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		fmt.Fprintf(e.stdout, "%s  %s\ncreated %s\n", p.Key, p.Name, p.CreatedAt.Local().Format(timeFormat))
		fmt.Fprintf(e.stdout, "kind: %s\nglossary: %s\nadrs: %s\n", p.Kind, modeOrUnset(p.Glossary), modeOrUnset(p.ADRs))
		if p.Description != "" {
			fmt.Fprintf(e.stdout, "\n%s\n", p.Description)
		}
		if p.Notes != "" {
			fmt.Fprintf(e.stdout, "\nnotes:\n%s\n", p.Notes)
		}
		return nil

	case "set":
		p, raw, err := c.UpdateProject(e.ctx, pos[0], patch)
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		fmt.Fprintf(e.stdout, "updated project %s\n", p.Key)
		return nil
	}

	if err := c.DeleteProject(e.ctx, pos[0], fv.bool("force")); err != nil {
		return err
	}
	if cf.json {
		// DELETE returns 204 with an empty body; emit {} so -j stays valid JSON.
		e.printRaw([]byte("{}"))
		return nil
	}
	fmt.Fprintf(e.stdout, "deleted project %s\n", strings.ToUpper(pos[0]))
	return nil
}

func modeOrUnset(mode string) string {
	if mode == "" {
		return "not set"
	}
	return mode
}

// repoKey resolves the normal project matching the current git repository's
// name (case-insensitively). Outside a repository both key and repo are "".
func (e *env) repoKey(c *client.Client) (key, repo string, err error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	if repo = repoName(wd); repo == "" {
		return "", "", nil
	}
	ps, _, err := c.ListProjects(e.ctx)
	if err != nil {
		return "", "", err
	}
	for _, p := range ps {
		if p.Kind != store.EpicKind && strings.EqualFold(p.Name, repo) {
			return p.Key, repo, nil
		}
	}
	return "", repo, usageErr("no project for repository %q; add one with: et project add KEY %q", repo, repo)
}

// keyArg returns pos[0] when n positional args are supplied, or resolves the
// current repository's project key.
func (e *env) keyArg(c *client.Client, pos []string, n int, cmd string) (string, error) {
	if len(pos) == n {
		return pos[0], nil
	}
	key, repo, err := e.repoKey(c)
	if err == nil && repo == "" {
		err = usageErr("%s: no KEY given, and not in a git repository", cmd)
	}
	return key, err
}
