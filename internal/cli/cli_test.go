package cli

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/store"
)

func TestUsageStatuses(t *testing.T) {
	want := "Statuses: " + strings.Join(store.Statuses, ", ") + "."
	if !strings.Contains(clientUsage, want) {
		t.Errorf("clientUsage has no %q line", want)
	}
}

func TestUsageADRStatuses(t *testing.T) {
	want := "ADR statuses: " + strings.Join(store.ADRStatuses, ", ") + ". 'adr ls' shows only " +
		strings.Join(store.ActiveADRStatuses, ", ") + " unless --all."
	if !strings.Contains(clientUsage, want) {
		t.Errorf("clientUsage has no %q line", want)
	}
}

func TestUsageProjectSetFlags(t *testing.T) {
	for _, f := range []string{"--name", "--description", "--glossary", "--adrs", "--notes", "--kind"} {
		if !strings.Contains(clientUsage, f) {
			t.Errorf("clientUsage does not document project set %s", f)
		}
	}
}

func TestUsageKinds(t *testing.T) {
	for cmd, kinds := range map[string][]string{"project": store.ProjectKinds, "issue": store.IssueKinds} {
		want := "--kind " + strings.Join(kinds, "|")
		if n := strings.Count(helpFor(cmd), want); n != 2 {
			t.Errorf("%s usage has %q %d times, want 2 (add and set)", cmd, want, n)
		}
	}
}

func TestUsageBeforeClient(t *testing.T) {
	t.Setenv("TRACKER_URL", "http://127.0.0.1:1")
	tests := []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"issue", "bogus"}, 2, `unknown subcommand "bogus"`},
		{[]string{"issue"}, 2, "missing subcommand"},
		{[]string{"issue", "show"}, 2, "usage: et issue show REF"},
		{[]string{"issue", "add"}, 2, "usage: et issue add"},
		{[]string{"issue", "add", "ET", "x", "y"}, 2, "usage: et issue add"},
		{[]string{"issue", "ls", "ET", "OPS"}, 2, "usage: et issue ls"},
		{[]string{"issue", "set", "ET-1"}, 2, "nothing to change"},
		{[]string{"issue", "done"}, 2, "usage: et issue done REF... [--commit REV]"},
		{[]string{"issue", "start"}, 2, "usage: et issue start REF..."},
		{[]string{"issue", "done", "ET-1", "--commit", "no-such-rev"}, 1, "--commit no-such-rev"},
		{[]string{"issue", "start", "ET-1", "--commit", "HEAD"}, 2, "flag provided but not defined: -commit"},
		{[]string{"issue", "show", "ET-1", "-t", "foo"}, 2, "issue show: flag provided but not defined: -t"},
		{[]string{"issue", "start", "ET-1", "-s", "done"}, 2, "flag provided but not defined: -s"},
		{[]string{"project", "bogus"}, 2, `unknown subcommand "bogus"`},
		{[]string{"project", "ls", "ET"}, 2, "usage: et project ls"},
		{[]string{"project", "set", "ET"}, 2, "nothing to change"},
		{[]string{"project", "rm"}, 2, "usage: et project rm KEY"},
		{[]string{"project", "show", "ET", "-n", "x"}, 2, "flag provided but not defined: -n"},
		{[]string{"project", "add", "ET", "--kind", "big"}, 2, `unknown project kind "big"`},
		{[]string{"project", "set", "ET", "--kind", "big"}, 2, `unknown project kind "big"`},
		{[]string{"issue", "show", "ET-1", "--epic", "EPIC-1"}, 2, "flag provided but not defined: -epic"},
		{[]string{"issue", "add", "ET", "x", "--kind", "big"}, 2, `unknown issue kind "big"`},
		{[]string{"issue", "set", "ET-1", "--kind", ""}, 2, `unknown issue kind ""`},
		{[]string{"issue", "set", "ET-1"}, 2, "--epic or --kind"},
		{[]string{"issue", "add"}, 2, "[--kind normal|epic]"},
		{[]string{"issue", "ls", "--kind", "epic"}, 2, "flag provided but not defined: -kind"},
		{[]string{"adr"}, 2, "adr: missing subcommand"},
		{[]string{"adr", "bogus"}, 2, `unknown subcommand "bogus"`},
		{[]string{"adr", "ls", "ET", "OPS"}, 2, "usage: et adr ls [KEY]"},
		{[]string{"adr", "add"}, 2, "usage: et adr add"},
		{[]string{"project", "show", "ET", "OPS"}, 2, "usage: et project show [KEY]"},
		{[]string{"adr", "show"}, 2, "usage: et adr show KEY-ADR-N"},
		{[]string{"adr", "set", "ET-ADR-1"}, 2, "nothing to change"},
		{[]string{"adr", "ls", "ET", "-s", "accepted"}, 2, "adr ls: flag provided but not defined: -s"},
		{[]string{"adr", "add", "ET", "x", "-t", "y"}, 2, "flag provided but not defined: -t"},
		{[]string{"adr", "show", "ET-ADR-1"}, 1, "127.0.0.1:1"},
		{[]string{"issue", "show", "ET-1"}, 1, "127.0.0.1:1"},
		{[]string{"project", "set", "ET", "-n", "x"}, 1, "127.0.0.1:1"},
		{[]string{"issue", "set", "ET-1", "--epic", ""}, 1, "127.0.0.1:1"},
		{[]string{"issue", "set", "ET-1", "--kind", "epic"}, 1, "127.0.0.1:1"},
		{[]string{"issue", "add", "ET", "x", "--kind", "normal"}, 1, "127.0.0.1:1"},
	}
	check := func(args []string, wantCode int, msg string) {
		t.Helper()
		code, _, stderr := runCLI(t, "", args...)
		if code != wantCode || !strings.Contains(stderr, msg) {
			t.Errorf("%q: exit %d, want %d with %q; stderr:\n%s", args, code, wantCode, msg, stderr)
		}
	}
	for _, tt := range tests {
		check(tt.args, tt.code, tt.msg)
	}

	t.Setenv("TRACKER_URL", "")
	t.Setenv("TRACKER_SOCKET", "/nonexistent/tracker.sock")
	for _, tt := range tests {
		if tt.code == 2 {
			check(tt.args, tt.code, tt.msg)
		}
	}
}

func TestFlagErrors(t *testing.T) {
	t.Setenv("TRACKER_URL", "http://127.0.0.1:1")
	for _, tt := range []struct {
		args []string
		hint string
	}{
		{[]string{"issue", "show", "X", "-t", "foo"}, "et issue show -h"},
		{[]string{"i", "done", "-x"}, "et issue done -h"},
		{[]string{"issue", "list", "-x"}, "et issue -h"},
		{[]string{"comment", "ET-1", "hi", "-x"}, "et comment -h"},
		{[]string{"serve", "--bogus"}, "et serve -h"},
		{[]string{"serve", "--allow", "nope"}, "et serve -h"},
		{[]string{"serve", "--host", "tracker.lan:7878"}, "et serve -h"},
		{[]string{"service", "install", "--host", "*.lan"}, "et service -h"},
		{[]string{"install", "--bogus"}, "et install -h"},
		{[]string{"install", "service", "--bogus"}, "et install service -h"},
		{[]string{"adr", "bogus"}, "et adr -h"},
		{[]string{"project"}, "et project -h"},
		{[]string{"bogus"}, "et help"},
	} {
		code, _, stderr := runCLI(t, "", tt.args...)
		want := "\nrun '" + tt.hint + "' for usage\n"
		if code != 2 || strings.Count(stderr, "\n") != 2 || !strings.HasPrefix(stderr, "error: ") || !strings.HasSuffix(stderr, want) {
			t.Errorf("%q: exit %d, want 2 with a two-line error ending %q; stderr:\n%s", tt.args, code, want, stderr)
		}
	}

	code, stdout, stderr := runCLI(t, "", "issue", "show", "-h")
	if code != 0 || !strings.Contains(stdout, "  et issue show REF") || strings.Contains(stdout, "et issue ls") ||
		!strings.Contains(stdout, "Client flags") || stderr != "" {
		t.Errorf("issue show -h: exit %d, want 0 with issue show's help on stdout\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "", "serve", "-h")
	if code != 0 || !strings.Contains(stdout, "--allow") || strings.Contains(stdout, "Client flags") || stderr != "" {
		t.Errorf("serve -h: exit %d, want 0 with serve's help on stdout\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}

func TestSubcommandHelp(t *testing.T) {
	t.Setenv("TRACKER_URL", "http://127.0.0.1:1")
	for _, cmd := range []string{"issue", "project", "adr", "install", "uninstall", "service", "completion"} {
		for _, h := range []string{"-h", "--help", "help"} {
			code, stdout, stderr := runCLI(t, "", cmd, h)
			if code != 0 || stdout != helpFor(cmd) || stderr != "" {
				t.Errorf("%s %s: exit %d, want 0 with its help on stdout\n%s\nstderr:\n%s", cmd, h, code, stdout, stderr)
			}
		}
	}
	for _, h := range []string{"help", "-h", "--help"} {
		if code, stdout, _ := runCLI(t, "", h); code != 0 || stdout != usage {
			t.Errorf("et %s: exit %d, want 0 with the whole usage", h, code)
		}
	}
}

func TestHelpFor(t *testing.T) {
	for _, notes := range helpNotes {
		for _, n := range append(notes, clientFlagsNote) {
			if !strings.Contains(usage, "\n\n"+n) {
				t.Errorf("no usage paragraph starts with %q", n)
			}
		}
	}
	for _, line := range strings.Split(usage, "\n") {
		f, ok := strings.CutPrefix(line, "  et ")
		if !ok {
			continue
		}
		owner := strings.Fields(f)[0]
		for _, c := range cmdSpecs {
			if c.name == "help" {
				continue
			}
			if got := strings.Contains(helpFor(c.name), line+"\n"); got != (c.name == owner) {
				t.Errorf("%s help has %q: %v", c.name, line, got)
			}
		}
	}
	ls := helpFor("issue ls")
	if !strings.Contains(ls, "  et issue ls ") || strings.Contains(ls, "et issue add") || !strings.Contains(ls, "Statuses:") {
		t.Errorf("issue ls help:\n%s", ls)
	}
	done := helpFor("issue done")
	if !strings.Contains(done, "start|review|done") || !strings.Contains(done, "--commit REV") || strings.Contains(done, "et issue ls") {
		t.Errorf("issue done help:\n%s", done)
	}
	if got := helpFor("install service"); got != helpFor("install") {
		t.Errorf("install service help differs from install's:\n%s", got)
	}
	if got := helpFor("issue bogus"); got != helpFor("issue") {
		t.Errorf("an unknown subcommand should get the command's help:\n%s", got)
	}
}

func TestRunInterrupt(t *testing.T) {
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-r.Context().Done()
	}))
	defer srv.Close()
	t.Setenv("TRACKER_URL", srv.URL)

	go func() {
		<-arrived
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	}()
	code, _, stderr := runCLI(t, "", "issue", "show", "ET-1")
	if code != 130 || !strings.Contains(stderr, "interrupted") {
		t.Errorf("exit %d, want 130 with %q; stderr:\n%s", code, "interrupted", stderr)
	}
}

func TestFlagAliases(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	status := fs.String("status", "", "")
	all := fs.Bool("all", false, "")
	alias(fs, "s", "status")
	alias(fs, "a", "all")
	if _, err := parse(fs, []string{"ET", "-s", "done", "-a"}); err != nil {
		t.Fatal(err)
	}
	if *status != "done" || !*all {
		t.Errorf("status=%q all=%v", *status, *all)
	}
	if set := setFlags(fs); !set["status"] || !set["all"] || set["s"] {
		t.Errorf("setFlags = %v, want long names", set)
	}
}

func TestBindFlags(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	var addr string
	var seen []string
	fv := bindFlags(fs, []flagSpec{
		{long: "addr", short: "a", value: true, def: "x:1", desc: "addr", help: "listen address"},
		{long: "allow", value: true, desc: "allow"},
		{long: "dir", value: true, def: "/d", desc: "dir"},
		{long: "quiet", short: "q", desc: "quiet"},
	}, map[string]any{
		"addr":  &addr,
		"allow": func(v string) error { seen = append(seen, v); return nil },
	})
	if got := fs.Lookup("addr"); got.DefValue != "x:1" || got.Usage != "listen address" {
		t.Errorf("--addr default %q, help %q", got.DefValue, got.Usage)
	}
	if got := fs.Lookup("dir").Usage; got != "dir" {
		t.Errorf("--dir help = %q, want its desc", got)
	}
	if _, err := parse(fs, []string{"-a", "y:2", "--allow", "1", "--allow", "2", "-q"}); err != nil {
		t.Fatal(err)
	}
	if addr != "y:2" || !slices.Equal(seen, []string{"1", "2"}) || fv.str("dir") != "/d" || !fv.bool("quiet") {
		t.Errorf("addr=%q allow=%q dir=%q quiet=%v", addr, seen, fv.str("dir"), fv.bool("quiet"))
	}
}

func TestBindFlagsUnknownVar(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("binding --nope, which has no flagSpec, did not panic")
		}
	}()
	var s string
	bindFlags(flag.NewFlagSet("t", flag.ContinueOnError), []flagSpec{{long: "addr", value: true}}, map[string]any{"nope": &s})
}
