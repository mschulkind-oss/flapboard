package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_GitHubEnableDisableSiding(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:8311\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := cmdGithub([]string{"enable", "--siding", "pi", "--config", cfgPath}, &out, &errOut); err != nil {
		t.Fatalf("enable --siding: %v", err)
	}
	if !strings.Contains(out.String(), "siding pi enabled: true") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "- pi") || strings.Contains(string(raw), "enabled: true") {
		t.Fatalf("config after siding enable:\n%s", raw)
	}

	out.Reset()
	if err := cmdGithub([]string{"disable", "--siding", "pi", "--config", cfgPath}, &out, &errOut); err != nil {
		t.Fatalf("disable --siding: %v", err)
	}
	if !strings.Contains(out.String(), "siding pi enabled: false") {
		t.Fatalf("unexpected output: %q", out.String())
	}

	// Bare legacy forms still toggle the global flag.
	out.Reset()
	if err := cmdGithub([]string{"enable", "--config", cfgPath}, &out, &errOut); err != nil {
		t.Fatalf("bare enable: %v", err)
	}
	if !strings.Contains(out.String(), "github_upstream.enabled: true") {
		t.Fatalf("bare enable output: %q", out.String())
	}
	out.Reset()
	if err := cmdGithub([]string{"disable", "--config", cfgPath}, &out, &errOut); err != nil {
		t.Fatalf("bare disable: %v", err)
	}
	if !strings.Contains(out.String(), "github_upstream.enabled: false") {
		t.Fatalf("bare disable output: %q", out.String())
	}
}
