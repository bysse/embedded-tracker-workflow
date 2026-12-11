package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bysse/embedded-tracker-workflow/internal/client"
	"github.com/bysse/embedded-tracker-workflow/internal/store"
)

func TestListenUnix(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "sub", "t.sock")

	l, err := listenUnix(sock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listenUnix(sock); err == nil || !strings.Contains(err.Error(), "already serving") {
		t.Errorf("second listener on live socket: %v", err)
	}
	if fi, _ := os.Stat(sock); fi.Mode().Perm() != 0o666 {
		t.Errorf("mode = %v, want 0666", fi.Mode().Perm())
	}

	// Simulate a crash where the socket path remains with no active listener.
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close()
	l, err = listenUnix(sock)
	if err != nil {
		t.Fatalf("stale socket not replaced: %v", err)
	}
	_ = l.Close()

	plain := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(plain, nil, 0o644)
	if _, err := listenUnix(plain); err == nil {
		t.Error("expected error for non-socket path")
	}
}

func TestServeShutdown(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "t.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr syncBuffer
	e := &env{stdin: strings.NewReader(""), stdout: io.Discard, stderr: &stderr, ctx: ctx}
	done := make(chan error, 1)
	go func() {
		done <- e.serve([]string{"--addr", "", "--socket", sock, "--db", filepath.Join(dir, "t.db"), "--host", "et.example", "--update-check", "0"})
	}()

	c := client.New("unix://" + sock)
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := c.Healthz(ctx); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("server never answered; stderr:\n%s", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return after cancel")
	}
	for _, want := range []string{"pruning done/closed issues untouched for 90 days", "shut down"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
	if strings.Contains(stderr.String(), "trusting Host") {
		t.Errorf("socket-only server logs trusted Host names:\n%s", stderr.String())
	}
	if _, err := os.Lstat(sock); err == nil {
		t.Error("socket file left behind")
	}
}

func TestPruneLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.CreateProject(ctx, store.Project{Key: "ET"}); err != nil {
		t.Fatal(err)
	}
	done := "done"
	for range 3 {
		is, err := st.CreateIssueWith(ctx, "ET", store.NewIssue{Title: "Old"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateIssue(ctx, is.Ref, store.IssuePatch{Status: &done}); err != nil {
			t.Fatal(err)
		}
	}
	var logs syncBuffer
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		pruneLoop(ctx, st, 0, 20*time.Millisecond, log.New(&logs, "", 0))
	}()

	waitFor := func(ref string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := st.GetIssue(ctx, ref); errors.Is(err, store.ErrNotFound) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never pruned; log:\n%s", ref, logs.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("ET-2")
	if _, err := st.CreateIssueWith(ctx, "ET", store.NewIssue{Title: "New"}); err != nil {
		t.Fatal(err)
	}
	waitFor("ET-3")
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("pruneLoop did not return after cancel")
	}
	for _, want := range []string{"pruned ET-1 [done] Old", "pruned ET-2", "pruned ET-3"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, logs.String())
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestOpenListeners(t *testing.T) {
	dir := t.TempDir()
	ls, err := openListeners(nil, "127.0.0.1:0", filepath.Join(dir, "t.sock"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 2 || ls[0].Addr().Network() != "tcp" || ls[1].Addr().Network() != "unix" {
		t.Errorf("listeners = %v, want tcp then unix", ls)
	}
	for _, l := range ls {
		_ = l.Close()
	}

	plain := filepath.Join(dir, "file")
	_ = os.WriteFile(plain, nil, 0o644)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	if _, err := openListeners(nil, addr, plain); err == nil {
		t.Fatal("expected error for a non-socket path")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Errorf("TCP listener left open after the socket failed: %v", err)
	} else {
		_ = l.Close()
	}

	activated := []net.Listener{ls[0]}
	if got, err := openListeners(activated, addr, plain); err != nil || len(got) != 1 || got[0] != ls[0] {
		t.Errorf("socket-activated: %v, %v; want only the activated listener", got, err)
	}
}
