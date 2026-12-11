package update

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bysse/embedded-tracker-workflow/internal/version"
)

func TestCheckerReleases(t *testing.T) {
	var ua, accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		accept = r.Header.Get("Accept")
		if r.URL.Path != "/repos/o/r/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"tag_name": "v1.10.0",
			"html_url": "https://github.com/o/r/releases/tag/v1.10.0",
		})
	}))
	defer srv.Close()

	tests := []struct {
		name      string
		cur       version.Info
		wantAvail bool
	}{
		{
			name:      "newer semver release",
			cur:       version.Info{Version: "v1.2.0"},
			wantAvail: true,
		},
		{
			name:      "same semver release",
			cur:       version.Info{Version: "v1.10.0"},
			wantAvail: false,
		},
		{
			name:      "older semver release",
			cur:       version.Info{Version: "v1.11.0"},
			wantAvail: false,
		},
		{
			name:      "prerelease behind release",
			cur:       version.Info{Version: "v1.10.0-rc.1"},
			wantAvail: true,
		},
		{
			name:      "dev with commit and published release",
			cur:       version.Info{Version: "dev", Commit: "abc1234def56"},
			wantAvail: true,
		},
		{
			name:      "dev without commit and published release",
			cur:       version.Info{Version: "dev"},
			wantAvail: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := New(Config{
				Repo:     "o/r",
				Interval: time.Hour,
				BaseURL:  srv.URL,
				Current:  func() version.Info { return tc.cur },
			})
			c.Check(context.Background())

			if ua != "embedded-tracker" {
				t.Errorf("User-Agent = %q, want embedded-tracker", ua)
			}
			if accept != "application/vnd.github+json" {
				t.Errorf("Accept = %q, want application/vnd.github+json", accept)
			}
			st := c.Status()
			if st == nil {
				t.Fatal("Status() = nil, want non-nil")
			}
			if st.Available != tc.wantAvail {
				t.Errorf("Available = %v, want %v (cur=%+v)", st.Available, tc.wantAvail, tc.cur)
			}
			if st.Latest != "v1.10.0" {
				t.Errorf("Latest = %q, want v1.10.0", st.Latest)
			}
			if st.URL != "https://github.com/o/r/releases/tag/v1.10.0" {
				t.Errorf("URL = %q", st.URL)
			}
			if st.Current != tc.cur.String() {
				t.Errorf("Current = %q, want %q", st.Current, tc.cur.String())
			}
			if st.CheckedAt.IsZero() {
				t.Error("CheckedAt is zero")
			}
		})
	}
}

func TestCheckerCommitsFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			http.NotFound(w, r)
		case "/repos/o/r/commits/main":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"sha":      "abcdef1234567890abcdef1234567890abcdef12",
				"html_url": "https://github.com/o/r/commit/abcdef1234567890abcdef1234567890abcdef12",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tests := []struct {
		name      string
		commit    string
		wantAvail bool
	}{
		{name: "matching 12-char commit", commit: "abcdef123456", wantAvail: false},
		{name: "matching 7-char commit", commit: "abcdef1", wantAvail: false},
		{name: "different commit", commit: "111111222222", wantAvail: true},
		{name: "empty commit", commit: "", wantAvail: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := New(Config{
				Repo:     "o/r",
				Interval: time.Hour,
				BaseURL:  srv.URL,
				Current:  func() version.Info { return version.Info{Version: "dev", Commit: tc.commit} },
			})
			c.Check(context.Background())

			st := c.Status()
			if st == nil {
				t.Fatal("Status() = nil")
			}
			if st.Available != tc.wantAvail {
				t.Errorf("Available = %v, want %v", st.Available, tc.wantAvail)
			}
			if st.Latest != "abcdef123456" {
				t.Errorf("Latest = %q, want abcdef123456", st.Latest)
			}
			if st.URL != "https://github.com/o/r/commit/abcdef1234567890abcdef1234567890abcdef12" {
				t.Errorf("URL = %q", st.URL)
			}
		})
	}
}

func TestCheckerErrorsPreservePreviousStatus(t *testing.T) {
	var fail atomic.Bool
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(int(statusCode.Load()))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"tag_name": "v2.0.0",
			"html_url": "https://github.com/o/r/releases/tag/v2.0.0",
		})
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	c := New(Config{
		Repo:     "o/r",
		Interval: time.Hour,
		BaseURL:  srv.URL,
		Current:  func() version.Info { return version.Info{Version: "v1.0.0"} },
		Logger:   log.New(&logBuf, "", 0),
	})

	// Error before any good check: Status remains nil.
	fail.Store(true)
	statusCode.Store(http.StatusForbidden)
	c.Check(context.Background())
	if st := c.Status(); st != nil {
		t.Fatalf("after initial error, Status() = %+v, want nil", st)
	}
	if !strings.Contains(logBuf.String(), "HTTP 403") {
		t.Errorf("expected logged 403 error, got %q", logBuf.String())
	}

	// Succeed once.
	fail.Store(false)
	c.Check(context.Background())
	good := c.Status()
	if good == nil || !good.Available || good.Latest != "v2.0.0" {
		t.Fatalf("after good check, Status() = %+v", good)
	}

	// Subsequent rate-limit error preserves good status.
	fail.Store(true)
	statusCode.Store(http.StatusTooManyRequests)
	c.Check(context.Background())
	after := c.Status()
	if after == nil || !after.Available || after.Latest != "v2.0.0" || !after.CheckedAt.Equal(good.CheckedAt) {
		t.Fatalf("rate-limit error changed status: %+v (want %+v)", after, good)
	}

	// Offline/closed server preserves good status without panicking.
	srv.Close()
	c.Check(context.Background())
	after = c.Status()
	if after == nil || !after.Available || after.Latest != "v2.0.0" {
		t.Fatalf("offline error changed status: %+v (want %+v)", after, good)
	}
}

func TestCheckerDisabled(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer srv.Close()

	for _, interval := range []time.Duration{0, -time.Minute} {
		c := New(Config{
			Repo:     "o/r",
			Interval: interval,
			BaseURL:  srv.URL,
		})
		ctx, cancel := context.WithCancel(context.Background())
		c.Start(ctx)
		c.Check(ctx)
		cancel()
		c.Wait()

		if st := c.Status(); st != nil {
			t.Errorf("interval %v: Status() = %+v, want nil", interval, st)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("disabled checker made %d HTTP requests, want 0", hits.Load())
	}
}

func TestCheckerPeriodicAndConcurrent(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		tag := "v1.0.0"
		if n >= 2 {
			tag = "v1.1.0"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"tag_name": tag,
			"html_url": "https://github.com/o/r/releases/tag/" + tag,
		})
	}))
	defer srv.Close()

	c := New(Config{
		Repo:     "o/r",
		Interval: 15 * time.Millisecond,
		BaseURL:  srv.URL,
		Current:  func() version.Info { return version.Info{Version: "v1.0.0"} },
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 20 {
				st := c.Status()
				if st != nil {
					// Mutating returned copy must not race or affect internal state.
					st.Latest = "mutated"
				}
				time.Sleep(time.Millisecond)
			}
		})
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := c.Status(); st != nil && st.Available && st.Latest == "v1.1.0" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := c.Status()
	if st == nil || !st.Available || st.Latest != "v1.1.0" {
		t.Fatalf("periodic check did not observe v1.1.0: %+v", st)
	}

	cancel()
	c.Wait()
	wg.Wait()
}
