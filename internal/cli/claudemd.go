package cli

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed claudemd/snippet.md
var claudeMDSnippet string

// The snippet sits between these markers, so install can replace it in place
// and uninstall can remove it without touching the rest of the file.
const (
	claudeMDBegin = "<!-- et:begin - managed by 'et install agents'; edits are overwritten -->"
	claudeMDEnd   = "<!-- et:end -->"
)

func defaultClaudeMD() string {
	return filepath.Join(homeDir(), ".claude", "CLAUDE.md")
}

func defaultCodexAGENTS() string {
	return filepath.Join(homeDir(), ".codex", "AGENTS.md")
}

func (e *env) claudeMDInstall(file string) error {
	block := claudeMDBegin + "\n" + claudeMDSnippet + claudeMDEnd + "\n"
	return e.claudeMDEdit(file, func(s string) (string, string, error) {
		out, found, err := upsertBlock(s, block)
		if found {
			return out, fmt.Sprintf("updated the et instructions in %s", file), err
		}
		return out, fmt.Sprintf("added the et instructions to %s", file), err
	})
}

func (e *env) claudeMDUninstall(file string) error {
	return e.claudeMDEdit(file, func(s string) (string, string, error) {
		out, err := removeBlock(s)
		return out, fmt.Sprintf("removed the et instructions from %s", file), err
	})
}

// claudeMDEdit rewrites file with edit, which also returns the message to
// print if that changed anything. A missing file reads as empty.
func (e *env) claudeMDEdit(file string, edit func(string) (out, msg string, err error)) error {
	old, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	updated, msg, err := edit(string(old))
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if updated == string(old) {
		fmt.Fprintf(e.stdout, "%s is up to date\n", file)
		return nil
	}
	if err := writeFileAtomic(file, []byte(updated), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, msg)
	return nil
}

// findBlock locates the marked block in s: s[start:end] is the block and the
// newline after it, if any. start is -1 if s has none. A begin marker with no
// end marker after it is an error: the block was damaged by hand, and
// appending a second one would bury that.
func findBlock(s string) (start, end int, err error) {
	// Older ets wrote other text after "et:begin".
	start = strings.Index(s, claudeMDBegin[:len("<!-- et:begin")])
	if start < 0 {
		return -1, -1, nil
	}
	n := strings.Index(s[start:], claudeMDEnd)
	if n < 0 {
		return 0, 0, fmt.Errorf("the et block has a begin marker but no %s after it; fix or remove it by hand", claudeMDEnd)
	}
	end = start + n + len(claudeMDEnd)
	if end < len(s) && s[end] == '\n' {
		end++
	}
	return start, end, nil
}

// upsertBlock swaps the marked block in s for block, or appends block if
// there is none. found reports whether s had one.
func upsertBlock(s, block string) (out string, found bool, err error) {
	start, end, err := findBlock(s)
	if err != nil {
		return "", false, err
	}
	if start >= 0 {
		return s[:start] + block + s[end:], true, nil
	}
	if s != "" {
		s = strings.TrimRight(s, "\n") + "\n\n"
	}
	return s + block, false, nil
}

// removeBlock drops the marked block from s, along with the blank line that
// separated it. s without a block comes back unchanged.
func removeBlock(s string) (string, error) {
	start, end, err := findBlock(s)
	if err != nil || start < 0 {
		return s, err
	}
	head, rest := strings.TrimRight(s[:start], "\n"), s[end:]
	if head != "" && rest != "" {
		head += "\n\n"
	} else if head != "" {
		head += "\n"
	}
	return head + strings.TrimLeft(rest, "\n"), nil
}
