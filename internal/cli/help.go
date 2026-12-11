package cli

import (
	"errors"
	"flag"
	"slices"
	"strings"
)

// helpError signals that a command asked for its help text via -h/--help.
type helpError struct{ cmd string }

func (e *helpError) Error() string { return "help requested" }
func (e *helpError) Unwrap() error { return flag.ErrHelp }

func helpErr(cmd string) error { return &helpError{cmd} }

// helpNotes lists the extra usage paragraphs shown for each command, matched by prefix.
var helpNotes = map[string][]string{
	"project": {"A KEY left out"},
	"issue":   {"A KEY left out", "Statuses:"},
	"adr":     {"A KEY left out", "ADR statuses:"},
}

// clientFlagsNote is the prefix of the client flags paragraph in usage.
const clientFlagsNote = "Client flags"

// helpFor extracts the section of usage describing cmd (and optionally a
// subcommand such as "issue ls"). Falls back to full usage if unknown.
func helpFor(cmd string) string {
	name, sub, _ := strings.Cut(cmd, " ")
	c := lookupCmd(name)
	if c == nil {
		return usage
	}
	notes := helpNotes[c.name]
	if c.client {
		notes = append(slices.Clip(notes), clientFlagsNote)
	}
	paras := strings.Split(strings.TrimSuffix(usage, "\n"), "\n\n")
	for _, narrow := range []bool{sub != "", false} {
		var out []string
		found := false
		for _, p := range paras {
			if slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(p, n) }) {
				out = append(out, p)
			} else if s := usageEntries(p, c.name, sub, narrow); s != "" {
				out, found = append(out, s), true
			}
		}
		if found {
			return strings.Join(out, "\n\n") + "\n"
		}
	}
	return usage
}

// usageEntries extracts matching command entries (and their heading, if any)
// from paragraph p.
func usageEntries(p, cmd, sub string, narrow bool) string {
	lines := strings.Split(p, "\n")
	var heading string
	if !strings.HasPrefix(lines[0], " ") {
		heading, lines = lines[0], lines[1:]
	}
	var out []string
	keep := false
	for _, l := range lines {
		if f, ok := strings.CutPrefix(l, "  et "); ok {
			w := strings.Fields(f)
			keep = w[0] == cmd && (!narrow || len(w) > 1 && namesSub(w[1], sub))
		} else if !strings.HasPrefix(l, "   ") {
			keep = false
		}
		if keep {
			out = append(out, l)
		}
	}
	if len(out) == 0 {
		return ""
	}
	if heading != "" {
		out = slices.Insert(out, 0, heading)
	}
	return strings.Join(out, "\n")
}

// namesSub reports whether word (e.g. "start|review|done" or "[service|agents]") names sub.
func namesSub(word, sub string) bool {
	return slices.Contains(strings.Split(strings.Trim(word, "[]"), "|"), sub)
}

// usageHint builds the help command hint printed after a usage error.
func usageHint(args []string) string {
	c := lookupCmd(args[0])
	if c == nil || c.name == "help" {
		return "et help"
	}
	cmd := c.name
	if len(args) > 1 && slices.Contains(c.subs, args[1]) {
		cmd += " " + args[1]
	}
	return "et " + cmd + " -h"
}

// isHelpErr reports whether err is a helpError and returns its target command.
func isHelpErr(err error) (string, bool) {
	var h *helpError
	if errors.As(err, &h) {
		return h.cmd, true
	}
	return "", false
}
