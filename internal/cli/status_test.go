package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/version"
)

func treeSum(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fmt.Fprintln(h, p)
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			_, _ = h.Write(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestStatus(t *testing.T) {
	startTestServer(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("PATH", "")

	selfVer := version.Current().String()
	wantServer := "current"
	if selfVer == "dev" || selfVer == "unknown" {
		selfVer = "abc1234 (2026-12-01)"
		wantServer = "version unknown"
	}
	self := build{version: selfVer, semver: "0.0.0-20261201000000-abc1234abcde"}

	claude := claudePlugin()
	writeFile(t, filepath.Join(claude.root, claude.manifest), `{"name": "et", "version": "`+self.semver+`"}`)
	exe, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(exe, claude.bin(), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, defaultClaudeMD(), "mine\n\n"+claudeMDBegin+"\nold\n"+claudeMDEnd+"\n")

	ag := antigravityPlugin()
	writeFile(t, filepath.Join(ag.root, ag.manifest), `{"name": "et", "version": "0.0.0-1"}`)
	writeFile(t, filepath.Join(defaultPrefix(), "bin", "et"), "#!/bin/sh\n")

	before := treeSum(t, home)
	e := &env{stdout: io.Discard, stderr: io.Discard, ctx: context.Background()}
	rows := e.statusRows(self)
	got := map[string]statusRow{}
	for _, r := range rows {
		got[r.name] = r
	}
	for name, want := range map[string]struct {
		state string
		stale bool
	}{
		"et":                       {self.version, false},
		"service":                  {"not installed", false},
		"sandbox":                  {"not installed", false},
		"installed et":             {"unreadable", true},
		"server":                   {wantServer, false},
		"Claude Code plugin":       {"current", false},
		"Claude Code instructions": {"stale", true},
		"Antigravity plugin":       {"stale", true},
	} {
		r, ok := got[name]
		if !ok {
			t.Errorf("no %s row in %+v", name, rows)
			continue
		}
		if r.state != want.state || r.stale != want.stale {
			t.Errorf("%s: state %q stale %v, want %q %v", name, r.state, r.stale, want.state, want.stale)
		}
	}
	if d := got["Antigravity plugin"].detail; !strings.Contains(d, "manifest 0.0.0-1") || !strings.Contains(d, "et unreadable") {
		t.Errorf("Antigravity detail = %q", d)
	}

	code, out, errOut := runCLI(t, "", "status")
	if code != 0 || !strings.Contains(out, "Claude Code plugin") || !strings.Contains(out, "differ from this et") {
		t.Errorf("et status: exit %d\n%s\n%s", code, out, errOut)
	}
	if code, _, errOut := runCLI(t, "", "status", "x"); code != 2 || !strings.Contains(errOut, `unexpected argument "x"`) {
		t.Errorf("et status x: exit %d\n%s", code, errOut)
	}
	if treeSum(t, home) != before {
		t.Error("et status changed files under HOME")
	}

	writeFile(t, installConfigPath(), "{not json")
	code, out, errOut = runCLI(t, "", "status")
	if code != 0 || !strings.Contains(out, "settings") || !strings.Contains(out, "unreadable: "+installConfigPath()) ||
		!strings.Contains(out, "installed et") {
		t.Errorf("corrupt settings: exit %d\n%s\n%s", code, out, errOut)
	}

	bin := t.TempDir()
	t.Setenv("PATH", bin)
	writeFile(t, filepath.Join(bin, "mybox"), "#!/bin/sh\necho version = 3\n")
	if err := os.Chmod(filepath.Join(bin, "mybox"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, installConfigPath(), `{"prefix": "`+defaultPrefix()+`", "sandbox_bin": "mybox"}`)
	for _, r := range e.statusRows(self) {
		if r.name == "sandbox" && r.state != "not registered" {
			t.Errorf("saved launcher: sandbox row %+v", r)
		}
	}
	t.Setenv("PATH", "")

	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(os.Getenv("HOME"), ".config"))
	code, out, _ = runCLI(t, "", "status")
	if code != 0 || !strings.Contains(out, "Antigravity plugin  not installed") || strings.Contains(out, "differ") {
		t.Errorf("empty home: exit %d\n%s", code, out)
	}
}
