package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeMD(t *testing.T) {
	for _, rel := range []string{filepath.Join(".claude", "CLAUDE.md"), filepath.Join(".codex", "AGENTS.md")} {
		t.Run(rel, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), rel)
			var out bytes.Buffer
			e := &env{stdout: &out}
			read := func() string { b, _ := os.ReadFile(file); return string(b) }

			// Into a missing file, then again: unchanged.
			if err := e.claudeMDInstall(file); err != nil {
				t.Fatal(err)
			}
			first := read()
			if !strings.HasPrefix(first, claudeMDBegin+"\n## Issue tracking") || !strings.HasSuffix(first, claudeMDEnd+"\n") {
				t.Errorf("fresh file:\n%s", first)
			}
			e.claudeMDInstall(file)
			if read() != first {
				t.Error("re-install changed the file")
			}

			// Next to existing content: appended after a blank line, replaced in
			// place when stale, and removed cleanly.
			os.WriteFile(file, []byte("# Mine\n\nkeep this\n"), 0o644)
			e.claudeMDInstall(file)
			if got := read(); !strings.HasPrefix(got, "# Mine\n\nkeep this\n\n"+claudeMDBegin) {
				t.Errorf("appended:\n%s", got)
			}
			stale := "# Mine\n\n" + claudeMDBegin + "\nold\n" + claudeMDEnd + "\n\n# After\n"
			os.WriteFile(file, []byte(stale), 0o644)
			e.claudeMDInstall(file)
			if got := read(); strings.Contains(got, "old\n") || !strings.HasSuffix(got, claudeMDEnd+"\n\n# After\n") {
				t.Errorf("replaced:\n%s", got)
			}
			e.claudeMDUninstall(file)
			if got := read(); got != "# Mine\n\n# After\n" {
				t.Errorf("removed: %q", got)
			}
			want := "added the et instructions to " + file + "\n" +
				file + " is up to date\n" +
				"added the et instructions to " + file + "\n" +
				"updated the et instructions in " + file + "\n" +
				"removed the et instructions from " + file + "\n"
			if out.String() != want {
				t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
			}
		})
	}
}

func TestClaudeMDUnterminatedBlock(t *testing.T) {
	file := filepath.Join(t.TempDir(), "CLAUDE.md")
	damaged := "# Mine\n\n" + claudeMDBegin + "\nhalf a block\n\n# After\n"
	os.WriteFile(file, []byte(damaged), 0o644)
	e := &env{stdout: io.Discard}
	for name, op := range map[string]func(string) error{"install": e.claudeMDInstall, "uninstall": e.claudeMDUninstall} {
		err := op(file)
		if err == nil || !strings.Contains(err.Error(), claudeMDEnd) {
			t.Errorf("%s: err = %v, want one naming the missing end marker", name, err)
		}
		if b, _ := os.ReadFile(file); string(b) != damaged {
			t.Errorf("%s changed the damaged file:\n%s", name, b)
		}
	}
}
