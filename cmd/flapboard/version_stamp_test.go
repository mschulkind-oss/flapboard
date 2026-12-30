package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersionStamp(t *testing.T) {
	for _, dirty := range []string{"false", "true"} {
		t.Run(dirty, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "flapboard")
			pkg := "github.com/mschulkind-oss/flapboard/internal/buildinfo"
			flags := "-X " + pkg + ".version=1.2.3-rc.1 -X " + pkg + ".commit=0123456789abcdef -X " + pkg + ".dirty=" + dirty + " -X " + pkg + ".buildTime=2026-01-02T03:04:05Z"
			if out, err := exec.Command("go", "build", "-trimpath", "-ldflags", flags, "-o", bin, ".").CombinedOutput(); err != nil {
				t.Fatalf("build: %v\n%s", err, out)
			}
			want := "flapboard 1.2.3-rc.1 (0123456"
			if dirty == "true" {
				want += "*"
			}
			want += ")\n"
			for _, arg := range []string{"version", "--version"} {
				out, err := exec.Command(bin, arg).CombinedOutput()
				if err != nil || string(out) != want {
					t.Fatalf("%s: %v %q, want %q", arg, err, out, want)
				}
			}
			// The health wire surface exposes all four stamps, not just version/commit.
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := listener.Addr().String()
			listener.Close()
			dir := t.TempDir()
			server := exec.Command(bin, "serve", "--dev", "--init-if-missing", "--config", filepath.Join(dir, "config.yaml"), "--store-dir", filepath.Join(dir, "store"), "--db-path", filepath.Join(dir, "index.db"), "--bind", addr)
			var log bytes.Buffer
			server.Stdout = &log
			server.Stderr = &log
			if err := server.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = server.Process.Kill(); _ = server.Wait() }()
			client := &http.Client{Timeout: time.Second}
			var info struct {
				Version   string
				Commit    string
				Dirty     bool
				BuildTime string `json:"build_time"`
			}
			ready := false
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				resp, err := client.Get("http://" + addr + "/v1/health")
				if err == nil {
					err = json.NewDecoder(resp.Body).Decode(&info)
					resp.Body.Close()
					if err == nil && resp.StatusCode == http.StatusOK {
						ready = true
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			if !ready {
				_ = server.Process.Kill()
				_ = server.Wait()
				t.Fatalf("health not ready: %s", log.String())
			}
			if info.Version != "1.2.3-rc.1" || info.Commit != "0123456" || info.Dirty != (dirty == "true") || info.BuildTime != "2026-01-02T03:04:05Z" {
				t.Fatalf("health stamps: %+v", info)
			}
			// Build time is not part of the terse CLI version; verify the linked settings too.
			out, err := exec.Command("go", "version", "-m", bin).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "-trimpath=true") {
				t.Fatalf("build settings: %v\n%s", err, out)
			}
		})
	}
}

func TestBridgeOnlyUnknownFlag(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "flapboard")
	if out, err := exec.Command("go", "build", "-tags", "bridge_only", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "watch", "--all-events").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "flag provided but not defined: -all-events") {
		t.Fatalf("watch: %v\n%s", err, out)
	}
}
