package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bysse/embedded-tracker-workflow/internal/version"
)

func TestVersionCommand(t *testing.T) {
	startTestServer(t)
	ver := version.Current().String()
	code, stdout, stderr := runCLI(t, "", "version")
	if code != 0 || !strings.HasPrefix(stdout, "et      "+ver+"\n") ||
		!strings.Contains(stdout, "server  "+ver+" at ") {
		t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	t.Setenv("TRACKER_URL", gone.URL)
	if code, stdout, _ = runCLI(t, "", "--version"); code != 0 || !strings.HasPrefix(stdout, "et      ") || !strings.Contains(stdout, "server  ") {
		t.Errorf("unreachable server: exit %d\n%s", code, stdout)
	}

	upd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","version":"v1.0.0","update":{"available":true,"current":"v1.0.0","latest":"v1.2.0","url":"https://github.com/o/r/releases/tag/v1.2.0"}}`))
	}))
	defer upd.Close()
	t.Setenv("TRACKER_URL", upd.URL)
	code, stdout, stderr = runCLI(t, "", "version")
	if code != 0 || !strings.Contains(stdout, "update  v1.2.0 available (https://github.com/o/r/releases/tag/v1.2.0)\n") {
		t.Errorf("with update: exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}

func TestStampVersion(t *testing.T) {
	b, err := stampVersion([]byte(`{"name": "et", "version": "0.0.0", "author": {"name": "x"}}`))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name, Version string
		Author        struct{ Name string }
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Name != "et" || m.Version != currentSemver() || m.Author.Name != "x" {
		t.Errorf("stamped:\n%s", b)
	}
}
