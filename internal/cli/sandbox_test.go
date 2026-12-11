package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSandboxSocketSpec(t *testing.T) {
	if got, want := sandboxSocketSpec(""), "$XDG_RUNTIME_DIR/embedded-tracker/tracker.sock:/run/sandbox/embedded-tracker.sock=TRACKER_SOCKET"; got != want {
		t.Errorf("default spec = %q, want %q", got, want)
	}
	if got := sandboxSocketSpec("/tmp/t.sock"); !strings.HasPrefix(got, "/tmp/t.sock:/run/sandbox/") {
		t.Errorf("custom spec = %q", got)
	}
}

func TestSandboxRow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	spec := sandboxSocketSpec("")
	args := filepath.Join(dir, "args")
	// stub writes a launcher that logs its arguments, prints show and exits
	// with code, using only shell builtins since PATH is just dir.
	stub := func(show string, code int) {
		t.Helper()
		writeFile(t, filepath.Join(dir, "show"), show)
		script := "#!/bin/sh\necho \"$@\" >> " + args + "\nwhile IFS= read -r l; do echo \"$l\"; done < " +
			filepath.Join(dir, "show") + "\nexit " + strconv.Itoa(code) + "\n"
		if err := os.WriteFile(filepath.Join(dir, "sandbox"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if r := sandboxRow("sandbox", spec, true); r.state != "not installed" || r.stale {
		t.Errorf("no launcher: %+v", r)
	}
	for _, c := range []struct {
		name, show string
		code       int
		service    bool
		state      string
		stale      bool
	}{
		{"registered", "version = 3\nsocket /other.sock:/run/sandbox/other.sock\nsocket " + spec + "\n", 0, true, "registered", false},
		{"missing", "version = 3\n", 0, true, "not registered", true},
		{"only per repo", "version = 3\n[repos.\"/x\"]\nsocket " + spec + "\n", 0, true, "not registered", true},
		{"missing, no service", "version = 3\n", 0, false, "not registered", false},
		{"other host path", "socket /tmp/t.sock:" + containerSocket + "=TRACKER_SOCKET\n", 0, true, "stale: /tmp/t.sock:" + containerSocket + "=TRACKER_SOCKET", true},
		{"failing", "", 1, true, "unreadable", false},
	} {
		stub(c.show, c.code)
		if r := sandboxRow("sandbox", spec, c.service); r.state != c.state || r.stale != c.stale {
			t.Errorf("%s: state %q stale %v, want %q %v", c.name, r.state, r.stale, c.state, c.stale)
		}
	}
	b, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "config --show" {
			t.Errorf("launcher called with %q, want only config --show", line)
		}
	}
}
