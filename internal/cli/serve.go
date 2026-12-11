package cli

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bysse/embedded-tracker-workflow/internal/server"
	"github.com/bysse/embedded-tracker-workflow/internal/store"
	"github.com/bysse/embedded-tracker-workflow/internal/update"
)

func (e *env) serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(e.stderr)

	allow := append([]netip.Prefix{}, server.DefaultAllow...)
	if v := os.Getenv("TRACKER_ALLOW"); v != "" {
		extra, err := server.ParseAllow(v)
		if err != nil {
			return usageErr("TRACKER_ALLOW: %v", err)
		}
		allow = append(allow, extra...)
	}
	var hosts []string
	if v := os.Getenv("TRACKER_HOSTS"); v != "" {
		extra, err := server.ParseHosts(v)
		if err != nil {
			return usageErr("TRACKER_HOSTS: %v", err)
		}
		hosts = extra
	}

	fv := bindFlags(fs, serveFlags(), map[string]any{
		"allow": func(v string) error {
			extra, err := server.ParseAllow(v)
			allow = append(allow, extra...)
			return err
		},
		"host": appendHosts(&hosts),
	})
	if _, err := parse(fs, args); err != nil {
		return err
	}

	addr, sock, dbPath := fv.str("addr"), fv.str("socket"), fv.str("db")
	pruneDays, err := parsePruneDays(fv.str("prune-days"))
	if err != nil {
		return usageErr("serve: %v", err)
	}
	updateInterval, err := parseUpdateCheck(fv.str("update-check"))
	if err != nil {
		return usageErr("serve: %v", err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	activated, err := systemdListeners()
	if err != nil {
		return err
	}
	if len(activated) == 0 && addr == "" && sock == "" {
		return usageErr("serve: --addr and --socket are both empty; nothing to listen on")
	}

	logger := log.New(e.stderr, "", log.LstdFlags)
	checker := update.New(update.Config{
		Interval: updateInterval,
		Logger:   logger,
	})
	srv := &http.Server{
		Handler:           server.New(st, allow, hosts, logger, server.WithUpdateCheck(checker.Status)),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext:       server.ConnContext,
	}

	listeners, err := openListeners(activated, addr, sock)
	if err != nil {
		return err
	}
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()

	overTCP := false
	for _, l := range listeners {
		switch {
		case len(activated) > 0:
			logger.Printf("listening on %s://%s (socket-activated)", l.Addr().Network(), l.Addr())
		case l.Addr().Network() == "unix":
			logger.Printf("listening on unix://%s", l.Addr())
		default:
			logger.Printf("listening on http://%s", l.Addr())
		}
		overTCP = overTCP || l.Addr().Network() != "unix"
	}
	if overTCP {
		cidrs := make([]string, len(allow))
		for i, p := range allow {
			cidrs[i] = p.String()
		}
		logger.Printf("allow %s", strings.Join(cidrs, ","))
		if len(hosts) > 0 {
			logger.Printf("trusting Host names %s", strings.Join(hosts, ","))
		}
	}
	logger.Printf("database %s", dbPath)

	if pruneDays > 0 {
		logger.Printf("pruning done/closed issues untouched for %d days, daily", pruneDays)
		ctx, stop := context.WithCancel(e.ctx)
		pruned := make(chan struct{})
		go func() {
			defer close(pruned)
			pruneLoop(ctx, st, time.Duration(pruneDays)*24*time.Hour, 24*time.Hour, logger)
		}()
		defer func() {
			stop()
			<-pruned
		}()
	}

	if updateInterval > 0 {
		logger.Printf("checking for updates every %s", updateInterval)
		ctx, stop := context.WithCancel(e.ctx)
		checker.Start(ctx)
		defer func() {
			stop()
			checker.Wait()
		}()
	}

	errc := make(chan error, len(listeners))
	for _, l := range listeners {
		go func() { errc <- srv.Serve(l) }()
	}

	running := len(listeners)
	var serveErr error
	select {
	case <-e.ctx.Done():
	case serveErr = <-errc:
		running--
		logger.Printf("listener failed: %v; shutting down", serveErr)
	}
	if err := shutdown(srv); err != nil {
		logger.Printf("shutdown: %v; closing remaining connections", err)
	}
	for range running {
		<-errc
	}
	logger.Print("shut down")
	return serveErr
}

// pruneLoop prunes finished issues older than age immediately and on each tick.
func pruneLoop(ctx context.Context, st *store.Store, age, interval time.Duration, logger *log.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		is, err := st.PruneIssues(ctx, "", age, false)
		if err != nil && ctx.Err() == nil {
			logger.Printf("prune: %v", err)
		}
		for _, i := range is {
			logger.Printf("pruned %s [%s] %s", i.Ref, i.Status, oneLine(i.Title, 70))
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// openListeners returns activated listeners if present, otherwise binds TCP
// (addr) and Unix socket (sock) listeners as configured.
func openListeners(activated []net.Listener, addr, sock string) ([]net.Listener, error) {
	if len(activated) > 0 {
		return activated, nil
	}
	var ls []net.Listener
	if addr != "" {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
		ls = append(ls, l)
	}
	if sock != "" {
		l, err := listenUnix(sock)
		if err != nil {
			for _, open := range ls {
				_ = open.Close()
			}
			return nil, err
		}
		ls = append(ls, l)
	}
	return ls, nil
}

func serveFlags() []flagSpec {
	return append([]flagSpec{
		{long: "addr", value: true, def: envOr("TRACKER_ADDR", defaultAddr),
			desc: "TCP listen address", help: `TCP listen address ("" disables TCP)`},
		{long: "socket", short: "s", value: true, file: true, def: envOr("TRACKER_SOCKET", defaultSocketPath()),
			desc: "unix socket path", help: `unix socket path ("" disables the socket)`},
		{long: "db", short: "d", value: true, file: true, def: envOr("TRACKER_DB", store.DefaultPath()),
			desc: "SQLite database path"},
		{long: "prune-days", value: true, def: envOr("TRACKER_PRUNE_DAYS", strconv.Itoa(defaultPruneDays)),
			desc: "prune age in days", help: "daily, delete done/closed issues not updated for this many days (0 disables)"},
		{long: "update-check", value: true, def: envOr("TRACKER_UPDATE_CHECK", defaultUpdateCheck),
			desc: "update check interval", help: "check GitHub for newer releases on this interval (0 disables)"},
	}, accessFlags...)
}

const defaultUpdateCheck = "24h"

func parsePruneDays(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("--prune-days needs a whole number of days, 0 or more")
	}
	return n, nil
}

func parseUpdateCheck(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("--update-check needs a non-negative duration (e.g. 24h, or 0 to disable)")
	}
	return d, nil
}

// accessFlags are shared between `et serve` and `et install`.
var accessFlags = []flagSpec{
	{long: "allow", value: true, desc: "extra client CIDRs",
		help: `extra client CIDRs/IPs to accept, comma-separated, repeatable ("all" = no filtering)`},
	{long: "host", value: true, desc: "extra trusted Host names",
		help: "extra Host header names to trust from browsers, comma-separated, repeatable"},
}

func appendHosts(hosts *[]string) func(string) error {
	return func(v string) error {
		extra, err := server.ParseHosts(v)
		*hosts = append(*hosts, extra...)
		return err
	}
}

func shutdown(srv *http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	return err
}

// listenUnix binds a Unix domain socket at path, removing a stale socket file
// left by an earlier crash while refusing to displace an active listener.
func listenUnix(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("another tracker is already serving on %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o666); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}
