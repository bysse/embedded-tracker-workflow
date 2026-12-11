package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/version"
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
