package main

import (
	"archive/zip"
	"encoding/csv"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSemverToPEP440(t *testing.T) {
	for input, want := range map[string]string{"1.2.3": "1.2.3", "1.2.3-rc.1": "1.2.3rc1", "1.2.3-beta.2": "1.2.3b2", "1.2.3-alpha.1": "1.2.3a1", "1.2.3-rc1": "1.2.3rc1", "1.2.3-beta-2": "1.2.3b2", "1.2.3-alpha3": "1.2.3a3"} {
		got, err := semverToPEP440(input)
		if err != nil || got != want {
			t.Errorf("%s: %q, %v; want %s", input, got, err, want)
		}
	}
	for _, input := range []string{"", "1.2", "../1.2.3", "1.2.3-rc.bad", "1.2.3-rc.01", "1.2.3-pre", "1.2.3-rc"} {
		if _, err := semverToPEP440(input); err == nil {
			t.Errorf("accepted invalid version %q", input)
		}
	}
}

func TestBuildWheelPrereleaseAndBinary(t *testing.T) {
	const version = "1.2.3-rc.1"
	root := repoRoot()
	bins, err := compileBinaries(version, runtime.GOOS, runtime.GOARCH, "go", "0123456789abcdef", t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	tag := platforms[runtime.GOOS+"-"+runtime.GOARCH].tag
	if tag == "" {
		t.Skip("no wheel platform for host")
	}
	wheel, err := buildWheel(bins, version, tag, t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(wheel) != "flapboard-1.2.3rc1-py3-none-"+tag+".whl" {
		t.Fatal(wheel)
	}
	zr, err := zip.OpenReader(wheel)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	files := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = body
	}
	prefix := "flapboard-1.2.3rc1.dist-info/"
	metadata := string(files[prefix+"METADATA"])
	if !strings.Contains(metadata, "Version: 1.2.3rc1\n") || !strings.Contains(metadata, "/blob/v1.2.3-rc.1/") {
		t.Fatal(metadata)
	}
	records, err := csv.NewReader(strings.NewReader(string(files[prefix+"RECORD"]))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != len(files) {
		t.Fatalf("RECORD entries %d != files %d", len(records), len(files))
	}
	seen := map[string]bool{}
	for _, row := range records {
		if len(row) != 3 || seen[row[0]] {
			t.Fatalf("bad RECORD row %q", row)
		}
		seen[row[0]] = true
		body, ok := files[row[0]]
		if !ok {
			t.Fatalf("missing %s", row[0])
		}
		if row[0] == prefix+"RECORD" {
			if row[1] != "" || row[2] != "" {
				t.Fatal(row)
			}
			continue
		}
		if row[1] != recordHash(body) || row[2] != strconv.Itoa(len(body)) {
			t.Fatalf("bad RECORD hash/size: %q", row)
		}
	}
	bin := filepath.Join(t.TempDir(), "flapboard")
	if err := os.WriteFile(bin, files["flapboard/bin/flapboard"], 0755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "flapboard "+version+" (0123456") {
		t.Fatalf("wheel binary: %v\n%s", err, out)
	}
}

func TestWheelBuildinfoStamps(t *testing.T) {
	flags := stampLdflags("1.2.3-rc.1", "0123456789abcdef")
	for _, want := range []string{".version=1.2.3-rc.1", ".commit=0123456789abcdef", ".dirty=", ".buildTime="} {
		if !strings.Contains(flags, versionPkg+want) {
			t.Errorf("missing stamp %s in %s", want, flags)
		}
	}
	btime := strings.Split(flags, ".buildTime=")
	if len(btime) != 2 {
		t.Fatal(flags)
	}
	if _, err := time.Parse(time.RFC3339, btime[1]); err != nil {
		t.Fatal(err)
	}
}

// TestReleaseVersionGrammarMatchesWorkflow keeps release-request.yml's eligibility
// grep and the wheel builder on the same grammar: every version the workflow accepts
// must map to a PEP 440 version, and the workflow must refuse what the builder refuses.
func TestReleaseVersionGrammarMatchesWorkflow(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release-request.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`grep -Eq '([^']+)'; then\s*\n\s*echo "::error::Invalid release version`).FindSubmatch(data)
	if m == nil {
		t.Fatal("release-request.yml has no release version eligibility pattern")
	}
	workflow := regexp.MustCompile(string(m[1]))
	for _, v := range []string{"1.2.3", "1.2.3-rc1", "1.2.3-rc.1", "1.2.3-rc-1", "1.2.3-alpha.1", "1.2.3-beta2", "10.0.0-beta.10"} {
		if !workflow.MatchString(v) {
			t.Errorf("workflow refuses %q", v)
		}
		if _, err := semverToPEP440(v); err != nil {
			t.Errorf("builder refuses %q accepted by workflow: %v", v, err)
		}
	}
	for _, v := range []string{"1.2.3-rc.01", "1.2.3-pre", "1.2.3-rc", "1.2", "v1.2.3", "1.2.3-rc.1+build"} {
		if workflow.MatchString(v) {
			t.Errorf("workflow accepts %q", v)
		}
		if _, err := semverToPEP440(v); err == nil {
			t.Errorf("builder accepts %q", v)
		}
	}
}
