package cli

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/client"
)

func TestParseDefaultGateway(t *testing.T) {
	const route = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00001CAC	00000000	0001	0	0	0	0000FFFF	0	0	0
eth0	00000000	01001CAC	0003	0	0	0	00000000	0	0	0
`
	if got := parseDefaultGateway(strings.NewReader(route)); got != "172.28.0.1" {
		t.Errorf("got %q, want 172.28.0.1", got)
	}
	noDefault := "Iface\tDestination\tGateway\neth0\t00001CAC\t00000000\n"
	if got := parseDefaultGateway(strings.NewReader(noDefault)); got != "" {
		t.Errorf("no default route: got %q", got)
	}
}

func serveHealthz(t *testing.T, status int) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "et") // keep path short for sun_path limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "t.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
	}))
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
	return sock
}

func TestDiscoverURL(t *testing.T) {
	sock := serveHealthz(t, http.StatusOK)
	t.Setenv("TRACKER_SOCKET", sock)
	if u, err := discoverURL(t.Context(), discoverTimeout); err != nil || u != "unix://"+sock {
		t.Errorf("healthy socket: got %q, %v", u, err)
	}

	t.Setenv("TRACKER_SOCKET", serveHealthz(t, http.StatusForbidden))
	if _, err := discoverURL(t.Context(), discoverTimeout); err == nil || !strings.Contains(err.Error(), "refused this client (403)") {
		t.Errorf("refusing socket: got %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := discoverURL(ctx, discoverTimeout); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: got %v, want context.Canceled", err)
	}
}

func TestWaitHealthy(t *testing.T) {
	if err := waitHealthy("unix://"+serveHealthz(t, http.StatusOK), time.Second); err != nil {
		t.Errorf("healthy: %v", err)
	}
	err := waitHealthy("unix://"+serveHealthz(t, http.StatusServiceUnavailable), 0)
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable {
		t.Errorf("unhealthy: got %v", err)
	}
}
