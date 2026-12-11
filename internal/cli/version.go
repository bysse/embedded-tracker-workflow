package cli

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/bysse/embedded-tracker-workflow/internal/update"
	"github.com/bysse/embedded-tracker-workflow/internal/version"
)

func (e *env) version(args []string) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return usageErr("version: unexpected argument %q", pos[0])
	}
	fmt.Fprintf(e.stdout, "et      %s\n", version.Current().String())

	cf := &clientFlags{url: envOr("TRACKER_URL", "")}
	c, err := cf.client(e.ctx)
	if err != nil {
		fmt.Fprintln(e.stdout, "server  not found")
		return nil
	}
	h, err := c.HealthzInfo(e.ctx)
	if err != nil {
		fmt.Fprintf(e.stdout, "server  %v\n", err)
		return nil
	}
	fmt.Fprintf(e.stdout, "server  %s at %s\n", cmp.Or(h.Version, "unknown (older than et version)"), cf.url)
	if h.Update != nil && h.Update.Available {
		fmt.Fprintln(e.stdout, formatUpdateNotice(h.Update))
	}
	return nil
}

func formatUpdateNotice(u *update.Status) string {
	if u.URL != "" {
		return fmt.Sprintf("update  %s available (%s)", u.Latest, u.URL)
	}
	return fmt.Sprintf("update  %s available", u.Latest)
}

// currentSemver returns a semver string suitable for plugin manifests.
func currentSemver() string {
	v := version.Current().Version
	if v == "" || v == "dev" {
		return "0.0.0"
	}
	return strings.TrimPrefix(v, "v")
}

// stampVersion sets the "version" field of plugin manifest JSON b to this build's semver.
func stampVersion(b []byte) ([]byte, error) {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	m["version"] = currentSemver()
	out, err := json.MarshalIndent(m, "", "  ")
	return append(out, '\n'), err
}
