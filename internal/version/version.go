// Package version reports build provenance embedded by the Go toolchain.
package version

import (
	"runtime/debug"
	"strings"
)

// Info describes the running binary's version metadata.
type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Dirty   bool   `json:"dirty,omitempty"`
	Go      string `json:"go,omitempty"`
}

// Current reads version info from runtime/debug.ReadBuildInfo.
func Current() Info {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return Info{Version: "dev"}
	}
	return fromBuildInfo(bi)
}

func fromBuildInfo(bi *debug.BuildInfo) Info {
	info := Info{
		Version: bi.Main.Version,
		Go:      bi.GoVersion,
	}
	if info.Version == "" || info.Version == "(devel)" {
		info.Version = "dev"
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if len(s.Value) > 12 {
				info.Commit = s.Value[:12]
			} else {
				info.Commit = s.Value
			}
		case "vcs.modified":
			info.Dirty = s.Value == "true"
		}
	}
	return info
}

// String renders a single-line human-readable version string.
func (i Info) String() string {
	var b strings.Builder
	v := i.Version
	if v == "" {
		v = "dev"
	}
	b.WriteString(v)
	if i.Commit != "" {
		b.WriteString(" (")
		b.WriteString(i.Commit)
		if i.Dirty {
			b.WriteString("-dirty")
		}
		b.WriteByte(')')
	} else if i.Dirty {
		b.WriteString(" (dirty)")
	}
	return b.String()
}
