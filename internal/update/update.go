// Package update periodically checks GitHub for newer releases or commits.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bysse/embedded-tracker-workflow/internal/version"
)

const (
	// DefaultRepo is the GitHub owner/repo checked for updates.
	DefaultRepo = "bysse/embedded-tracker-workflow"
	// DefaultInterval is how often the server checks GitHub for updates.
	DefaultInterval = 24 * time.Hour

	defaultBaseURL     = "https://api.github.com"
	defaultHTTPTimeout = 5 * time.Second
	maxResponseBytes   = 1 << 20
)

// Status describes the result of the most recent successful update check.
type Status struct {
	Available bool      `json:"available"`
	Current   string    `json:"current,omitempty"`
	Latest    string    `json:"latest,omitempty"`
	URL       string    `json:"url,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
}

// Config configures a Checker. Zero fields use sensible defaults.
type Config struct {
	Repo     string
	Interval time.Duration
	BaseURL  string
	HTTP     *http.Client
	Current  func() version.Info
	Logger   *log.Logger
}

// Checker queries GitHub on a schedule and caches the latest known Status.
type Checker struct {
	repo     string
	interval time.Duration
	baseURL  string
	http     *http.Client
	current  func() version.Info
	log      *log.Logger

	mu     sync.RWMutex
	status *Status

	wg sync.WaitGroup
}

// New constructs a Checker from cfg. When cfg.Interval <= 0, the checker is
// disabled and never makes network calls.
func New(cfg Config) *Checker {
	repo := cfg.Repo
	if repo == "" {
		repo = DefaultRepo
	}
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	cur := cfg.Current
	if cur == nil {
		cur = version.Current
	}
	return &Checker{
		repo:     repo,
		interval: cfg.Interval,
		baseURL:  baseURL,
		http:     hc,
		current:  cur,
		log:      cfg.Logger,
	}
}

// Start runs an immediate check in a background goroutine and repeats on
// interval until ctx is cancelled. It is a no-op when disabled (interval <= 0).
func (c *Checker) Start(ctx context.Context) {
	if c == nil || c.interval <= 0 {
		return
	}
	c.wg.Go(func() {
		c.check(ctx)
		t := time.NewTicker(c.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c.check(ctx)
			}
		}
	})
}

// Wait blocks until the background goroutine started by Start has exited.
func (c *Checker) Wait() {
	if c == nil {
		return
	}
	c.wg.Wait()
}

// Check runs a single update check synchronously. It is a no-op when disabled.
func (c *Checker) Check(ctx context.Context) {
	if c == nil || c.interval <= 0 {
		return
	}
	c.check(ctx)
}

// Status returns a copy of the latest successful check status, or nil when
// disabled or before any check has succeeded.
func (c *Checker) Status() *Status {
	if c == nil || c.interval <= 0 {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.status == nil {
		return nil
	}
	cp := *c.status
	return &cp
}

func (c *Checker) check(ctx context.Context) {
	st, err := c.fetchStatus(ctx)
	if err != nil {
		if c.log != nil && ctx.Err() == nil {
			c.log.Printf("update check: %v", err)
		}
		return
	}
	c.mu.Lock()
	c.status = st
	c.mu.Unlock()
}

func (c *Checker) fetchStatus(ctx context.Context) (*Status, error) {
	cur := c.current()
	now := time.Now().UTC()

	var rel struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	code, err := c.getJSON(ctx, "/repos/"+c.repo+"/releases/latest", &rel)
	if err == nil {
		if rel.TagName == "" {
			return nil, fmt.Errorf("release missing tag_name")
		}
		available := false
		curVer, curOK := parseSemver(cur.Version)
		latVer, latOK := parseSemver(rel.TagName)
		switch {
		case curOK && latOK:
			available = compareSemver(latVer, curVer) > 0
		case (cur.Version == "dev" || cur.Version == "") && cur.Commit != "":
			available = true
		}
		return &Status{
			Available: available,
			Current:   cur.String(),
			Latest:    rel.TagName,
			URL:       rel.HTMLURL,
			CheckedAt: now,
		}, nil
	}
	if code != http.StatusNotFound {
		return nil, err
	}

	var commit struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
	}
	if _, err := c.getJSON(ctx, "/repos/"+c.repo+"/commits/main", &commit); err != nil {
		return nil, err
	}
	if commit.SHA == "" {
		return nil, fmt.Errorf("commit missing sha")
	}
	latest := commit.SHA
	if len(latest) > 12 {
		latest = latest[:12]
	}
	available := cur.Commit != "" && !sameCommit(cur.Commit, commit.SHA)
	return &Status{
		Available: available,
		Current:   cur.String(),
		Latest:    latest,
		URL:       commit.HTMLURL,
		CheckedAt: now,
	}, nil
}

func (c *Checker) getJSON(ctx context.Context, path string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "embedded-tracker")
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return resp.StatusCode, fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return resp.StatusCode, fmt.Errorf("GET %s: %w", path, err)
	}
	return resp.StatusCode, nil
}

func sameCommit(cur, sha string) bool {
	a := strings.ToLower(cur)
	b := strings.ToLower(sha)
	if a == "" || b == "" {
		return false
	}
	if len(a) <= len(b) {
		return strings.HasPrefix(b, a)
	}
	return strings.HasPrefix(a, b)
}

type semver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(s string) (semver, bool) {
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return semver{}, false
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if hasPre && pre == "" {
		return semver{}, false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var nums [3]int
	for i, p := range parts {
		if !isDigits(p) {
			return semver{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{major: nums[0], minor: nums[1], patch: nums[2], pre: pre}, true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareSemver(a, b semver) int {
	if a.major != b.major {
		return cmpInt(a.major, b.major)
	}
	if a.minor != b.minor {
		return cmpInt(a.minor, b.minor)
	}
	if a.patch != b.patch {
		return cmpInt(a.patch, b.patch)
	}
	switch {
	case a.pre == "" && b.pre == "":
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	}
	pa := strings.Split(a.pre, ".")
	pb := strings.Split(b.pre, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		da, db := isDigits(pa[i]), isDigits(pb[i])
		switch {
		case da && db:
			na, _ := strconv.Atoi(pa[i])
			nb, _ := strconv.Atoi(pb[i])
			if na != nb {
				return cmpInt(na, nb)
			}
		case da != db:
			if da {
				return -1
			}
			return 1
		case pa[i] != pb[i]:
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(pa), len(pb))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
