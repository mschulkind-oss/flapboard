// Package buildinfo exposes the binary's version, git revision, build time, and embedded
// web-bundle digest from link-time ldflags with runtime/debug.ReadBuildInfo fallback.
package buildinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"runtime/debug"
	"sort"
	"strings"
	"sync"

	webdist "github.com/mschulkind-oss/flapboard/web"
)

// Link-time overrides injected via -ldflags "-X github.com/mschulkind-oss/flapboard/internal/buildinfo.<var>=...".
var (
	version   = ""
	commit    = ""
	dirty     = ""
	buildTime = ""
)

// Info describes the running binary and its embedded frontend bundle.
type Info struct {
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	Dirty         bool   `json:"dirty"`
	BuildTime     string `json:"build_time"`
	WebBundleHash string `json:"web_bundle"`
}

// CLIVersion formats a concise single-line version string for `flapboard --version`.
func (i Info) CLIVersion() string {
	v := i.Version
	if v == "" {
		v = "dev"
	}
	if i.Commit == "" || i.Commit == "unknown" {
		return v
	}
	sha := i.Commit
	if i.Dirty {
		sha += "*"
	}
	return v + " (" + sha + ")"
}

var (
	currentOnce sync.Once
	currentInfo Info
)

// Current returns the cached build metadata for the running process.
func Current() Info {
	currentOnce.Do(func() {
		bi, _ := debug.ReadBuildInfo()
		currentInfo = resolve(
			rawFlags{
				version:   version,
				commit:    commit,
				dirty:     dirty,
				buildTime: buildTime,
			},
			bi,
			webdist.Dist(),
		)
	})
	return currentInfo
}

type rawFlags struct {
	version   string
	commit    string
	dirty     string
	buildTime string
}

func resolve(flags rawFlags, bi *debug.BuildInfo, dist fs.FS) Info {
	info := Info{
		Version:   strings.TrimSpace(flags.version),
		Commit:    shortCommit(strings.TrimSpace(flags.commit)),
		BuildTime: strings.TrimSpace(flags.buildTime),
	}

	dirtySet := false
	if d := strings.ToLower(strings.TrimSpace(flags.dirty)); d != "" {
		dirtySet = true
		info.Dirty = d == "true" || d == "1" || d == "yes" || d == "dirty"
	}

	if bi != nil {
		if info.Version == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if info.Commit == "" {
					info.Commit = shortCommit(strings.TrimSpace(s.Value))
				}
			case "vcs.time":
				if info.BuildTime == "" {
					info.BuildTime = strings.TrimSpace(s.Value)
				}
			case "vcs.modified":
				if !dirtySet {
					info.Dirty = strings.EqualFold(strings.TrimSpace(s.Value), "true")
				}
			}
		}
	}

	if info.Version == "" {
		info.Version = "dev"
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	info.WebBundleHash = ComputeWebBundleHash(dist)
	return info
}

func shortCommit(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

// ComputeWebBundleHash returns the first 8 hex characters of SHA-256 over index.html
// bytes and sorted asset filenames inside dist, or "none" when index.html is absent.
func ComputeWebBundleHash(dist fs.FS) string {
	if dist == nil {
		return "none"
	}
	indexBytes, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		return "none"
	}
	h := sha256.New()
	_, _ = h.Write(indexBytes)

	if entries, err := fs.ReadDir(dist, "assets"); err == nil {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(name))
		}
	}

	sum := hex.EncodeToString(h.Sum(nil))
	if len(sum) > 8 {
		return sum[:8]
	}
	return sum
}
