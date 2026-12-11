package cli

import (
	"fmt"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/store"
)

// adrSubs maps ADR subcommand aliases to canonical names.
var adrSubs = map[string]string{
	"ls": "ls", "list": "ls",
	"add": "add", "new": "add", "create": "add",
	"show": "show", "get": "show", "view": "show",
	"set": "set", "edit": "set", "update": "set",
}

// adrFlags returns the subcommand-specific flags for adr.
func adrFlags(sub string) []flagSpec {
	switch adrSubs[sub] {
	case "ls":
		return []flagSpec{
			{long: "query", short: "q", value: true, desc: "text search"},
			{long: "all", short: "a", desc: "include superseded/deprecated"},
		}
	case "add":
		return []flagSpec{
			{long: "body", short: "b", value: true, desc: `body ("-" reads stdin)`},
			{long: "status", short: "s", value: true, values: store.ADRStatuses, desc: "status"},
		}
	case "set":
		return []flagSpec{
			{long: "body", short: "b", value: true, desc: `new body ("-" reads stdin)`},
			{long: "title", short: "t", value: true, desc: "new title"},
			{long: "status", short: "s", value: true, values: store.ADRStatuses, desc: "new status"},
		}
	}
	return nil
}

func (e *env) adr(args []string) error {
	if len(args) == 0 {
		return missingSub("adr")
	}
	if isHelp(args[0]) {
		return helpErr("adr")
	}
	sub, ok := adrSubs[args[0]]
	if !ok {
		return usageErr("adr: unknown subcommand %q", args[0])
	}

	fs, cf := newFlagSet("adr "+args[0], e.stderr)
	fv := addFlags(fs, adrFlags(sub))
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}

	var patch store.ADRPatch
	switch sub {
	case "ls":
		if len(pos) > 1 {
			return usageErr("usage: et adr ls [KEY] [-q TEXT] [--all]")
		}
	case "add":
		if len(pos) < 1 || len(pos) > 2 {
			return usageErr(`usage: et adr add [KEY] "Title" [-b BODY | -b -] [--status S]`)
		}
	case "show":
		if len(pos) != 1 {
			return usageErr("usage: et adr show KEY-ADR-N")
		}
	case "set":
		if len(pos) != 1 {
			return usageErr("usage: et adr set KEY-ADR-N [--status S] [--title T] [-b BODY | -b -]")
		}
		if t, ok := fv.given("title"); ok {
			patch.Title = &t
		}
		if s, ok := fv.given("status"); ok {
			patch.Status = &s
		}
		if raw, ok := fv.given("body"); ok {
			b, err := e.readArg(raw)
			if err != nil {
				return err
			}
			patch.Body = &b
		}
		if patch == (store.ADRPatch{}) {
			return usageErr("adr set: nothing to change (use --status, --title or -b)")
		}
	}

	c, err := cf.client(e.ctx)
	if err != nil {
		return err
	}
	switch sub {
	case "ls":
		var statuses []string
		if !fv.bool("all") {
			statuses = store.ActiveADRStatuses
		}
		key, err := e.keyArg(c, pos, 1, "adr ls")
		if err != nil {
			return err
		}
		as, raw, err := c.ListADRs(e.ctx, key, store.ADRFilter{
			Statuses: statuses,
			Query:    fv.str("query"),
		})
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		tw := e.table()
		fmt.Fprintln(tw, "REF\tSTATUS\tUPDATED\tTITLE")
		for _, a := range as {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Ref, a.Status, a.UpdatedAt.Local().Format(timeFormat), oneLine(a.Title, 70))
		}
		return tw.Flush()

	case "add":
		b, err := e.readArg(fv.str("body"))
		if err != nil {
			return err
		}
		key, err := e.keyArg(c, pos, 2, "adr add")
		if err != nil {
			return err
		}
		a, raw, err := c.CreateADR(e.ctx, key, pos[len(pos)-1], b, fv.str("status"))
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		fmt.Fprintf(e.stdout, "created %s: %s\n", a.Ref, a.Title)
		return nil

	case "show":
		a, raw, err := c.GetADR(e.ctx, pos[0])
		if err != nil {
			return err
		}
		if cf.json {
			e.printRaw(raw)
			return nil
		}
		e.printHeader(a.Ref, a.Title, a.Status, a.CreatedAt, a.UpdatedAt)
		if a.Body != "" {
			fmt.Fprintf(e.stdout, "\n%s\n", a.Body)
		}
		return nil
	}

	a, raw, err := c.UpdateADR(e.ctx, pos[0], patch)
	if err != nil {
		return err
	}
	if cf.json {
		e.printRaw(raw)
		return nil
	}
	fmt.Fprintf(e.stdout, "%s [%s] %s\n", a.Ref, a.Status, a.Title)
	return nil
}
