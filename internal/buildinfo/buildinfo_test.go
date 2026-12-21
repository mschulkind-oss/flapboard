package buildinfo

import (
	"runtime/debug"
	"testing"
	"testing/fstest"
)

func TestResolvePrefersLDFlagsOverBuildInfo(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Version: "v0.9.0"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "1111111222222222"},
			{Key: "vcs.time", Value: "2026-01-01T00:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}
	dist := fstest.MapFS{
		"index.html":          {Data: []byte("<html></html>")},
		"assets/app-abc.js":   {Data: []byte("console.log(1)")},
		"assets/app-abc.css":  {Data: []byte("body{}")},
	}

	got := resolve(rawFlags{
		version:   "v0.14.0",
		commit:    "abcdef1234567890",
		dirty:     "false",
		buildTime: "2026-04-20T14:22:00Z",
	}, bi, dist)

	if got.Version != "v0.14.0" {
		t.Fatalf("Version = %q, want v0.14.0", got.Version)
	}
	if got.Commit != "abcdef1" {
		t.Fatalf("Commit = %q, want abcdef1", got.Commit)
	}
	if got.Dirty {
		t.Fatalf("Dirty = true, want false (explicit ldflag override)")
	}
	if got.BuildTime != "2026-04-20T14:22:00Z" {
		t.Fatalf("BuildTime = %q, want 2026-04-20T14:22:00Z", got.BuildTime)
	}
	if len(got.WebBundleHash) != 8 {
		t.Fatalf("WebBundleHash = %q, want 8-char hex", got.WebBundleHash)
	}
	if got.CLIVersion() != "v0.14.0 (abcdef1)" {
		t.Fatalf("CLIVersion() = %q", got.CLIVersion())
	}
}

func TestResolveFallsBackToReadBuildInfoAndDefaults(t *testing.T) {
	bi := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "7d381a5deadbeef"},
			{Key: "vcs.time", Value: "2026-04-20T10:00:00Z"},
			{Key: "vcs.modified", Value: "true"},
		},
	}

	got := resolve(rawFlags{}, bi, fstest.MapFS{})
	if got.Version != "dev" {
		t.Fatalf("Version = %q, want dev", got.Version)
	}
	if got.Commit != "7d381a5" {
		t.Fatalf("Commit = %q, want 7d381a5", got.Commit)
	}
	if !got.Dirty {
		t.Fatalf("Dirty = false, want true")
	}
	if got.BuildTime != "2026-04-20T10:00:00Z" {
		t.Fatalf("BuildTime = %q", got.BuildTime)
	}
	if got.WebBundleHash != "none" {
		t.Fatalf("WebBundleHash = %q, want none when index.html missing", got.WebBundleHash)
	}
	if got.CLIVersion() != "dev (7d381a5*)" {
		t.Fatalf("CLIVersion() = %q", got.CLIVersion())
	}

	empty := resolve(rawFlags{}, nil, nil)
	if empty.Version != "dev" || empty.Commit != "unknown" || empty.WebBundleHash != "none" {
		t.Fatalf("empty resolve = %+v", empty)
	}
	if empty.CLIVersion() != "dev" {
		t.Fatalf("empty CLIVersion() = %q, want dev", empty.CLIVersion())
	}
}

func TestComputeWebBundleHashChangesWhenAssetsChange(t *testing.T) {
	a := ComputeWebBundleHash(fstest.MapFS{
		"index.html":        {Data: []byte("<html>1</html>")},
		"assets/app-111.js": {Data: []byte("")},
	})
	b := ComputeWebBundleHash(fstest.MapFS{
		"index.html":        {Data: []byte("<html>1</html>")},
		"assets/app-222.js": {Data: []byte("")},
	})
	if a == b || a == "none" || b == "none" {
		t.Fatalf("expected distinct non-empty hashes, got %q and %q", a, b)
	}
}
