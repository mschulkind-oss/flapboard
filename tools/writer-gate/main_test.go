package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeInv(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "inv.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	capV1 = "unknown-frontmatter-preserve/v1"
	now   = "2026-12-21T12:00:00Z"
)

// proven is a writer whose deployed binary was observed at now with the bridge capability.
func proven(name string) string {
	return `{"name":"` + name + `","kind":"hub-daemon","admitted":true,"capability":"` + capV1 + `",` +
		`"deployed":{"version":"v1.2.3","observed_capability":"` + capV1 + `","observed_at":"2026-12-20T00:00:00Z"}}`
}

func gate(t *testing.T, body string, extra ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	args := append([]string{"-inventory", writeInv(t, body), "-now", now}, extra...)
	code := run(args, &out, &errb)
	return code, errb.String()
}

func TestFeatureReleaseRefusesPreBridgeAdmittedWriter(t *testing.T) {
	code, stderr := gate(t, `{"bridge_capability":"`+capV1+`","writers":[`+proven("hub")+`,
		{"name":"old-pack","kind":"workspace-pack","admitted":true,"capability":"none"}]}`, "-feature")
	if code != 1 {
		t.Fatalf("exit = %d, want 1; stderr=%s", code, stderr)
	}
	if !strings.Contains(stderr, "old-pack") {
		t.Fatalf("stderr should name the lacking writer: %s", stderr)
	}
}

func TestBridgeReleaseAllowedWithoutDeployedEvidence(t *testing.T) {
	var out, errb bytes.Buffer
	p := writeInv(t, `{"bridge_capability":"`+capV1+`","writers":[
		{"name":"old-pack","kind":"workspace-pack","admitted":true,"capability":"none"}]}`)
	if code := run([]string{"-inventory", p}, &out, &errb); code != 0 {
		t.Fatalf("bridge release exit = %d, want 0", code)
	}
}

func TestFeatureRefusesMissingDeployedEvidence(t *testing.T) {
	code, stderr := gate(t, `{"bridge_capability":"`+capV1+`","writers":[
		{"name":"hub","kind":"hub-daemon","admitted":true,"capability":"`+capV1+`"}]}`, "-feature")
	if code != 1 || !strings.Contains(stderr, "hub") {
		t.Fatalf("exit = %d, want 1 naming hub; stderr=%s", code, stderr)
	}
}

func TestFeatureRefusesStaleOrMismatchedEvidence(t *testing.T) {
	cases := map[string]string{
		"stale":      `"deployed":{"version":"v1","observed_capability":"` + capV1 + `","observed_at":"2026-11-01T00:00:00Z"}`,
		"future":     `"deployed":{"version":"v1","observed_capability":"` + capV1 + `","observed_at":"2026-12-22T00:00:00Z"}`,
		"old-cap":    `"deployed":{"version":"v1","observed_capability":"none","observed_at":"2026-12-20T00:00:00Z"}`,
		"no-version": `"deployed":{"version":"","observed_capability":"` + capV1 + `","observed_at":"2026-12-20T00:00:00Z"}`,
		"bad-time":   `"deployed":{"version":"v1","observed_capability":"` + capV1 + `","observed_at":"yesterday"}`,
	}
	for name, dep := range cases {
		body := `{"bridge_capability":"` + capV1 + `","writers":[{"name":"hub","kind":"hub-daemon","admitted":true,"capability":"` + capV1 + `",` + dep + `}]}`
		if code, stderr := gate(t, body, "-feature"); code != 1 {
			t.Fatalf("%s: exit = %d, want 1; stderr=%s", name, code, stderr)
		}
	}
}

func TestNotAdmittedWriterDoesNotBlockFeature(t *testing.T) {
	code, stderr := gate(t, `{"bridge_capability":"`+capV1+`","writers":[
		{"name":"retired","kind":"workspace-pack","admitted":false,"capability":"none"},`+proven("hub")+`]}`, "-feature")
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%s", code, stderr)
	}
}

func TestMalformedInventoryExitsTwo(t *testing.T) {
	for name, body := range map[string]string{
		"empty writers": `{"bridge_capability":"` + capV1 + `","writers":[]}`,
		"unknown field": `{"bridge_capability":"` + capV1 + `","writers":[{"name":"h","admitted":true,"capability":"x","bogus":1}]}`,
		"no capability": `{"writers":[{"name":"h","admitted":true,"capability":"x"}]}`,
		"duplicate":     `{"bridge_capability":"` + capV1 + `","writers":[{"name":"h","admitted":true,"capability":"` + capV1 + `"},{"name":"h","admitted":true,"capability":"` + capV1 + `"}]}`,
	} {
		if code, _ := gate(t, body, "-feature"); code != 2 {
			t.Fatalf("%s: exit = %d, want 2", name, code)
		}
	}
}

// The committed inventory records no deployed observation, so the feature gate must refuse it and
// name every admitted writer; the bridge floor check still passes.
func TestCommittedInventoryRefusesFeatureUntilDeployedEvidence(t *testing.T) {
	var out, errb bytes.Buffer
	inv := "../../config/release/ticket-writers.json"
	if code := run([]string{"-inventory", inv, "-feature"}, &out, &errb); code != 1 {
		t.Fatalf("feature gate exit = %d, want 1; stderr=%s", code, errb.String())
	}
	for _, name := range []string{"flapboard-hub", "flapboard-cli"} {
		if !strings.Contains(errb.String(), name) {
			t.Fatalf("stderr should name %s: %s", name, errb.String())
		}
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"-inventory", inv}, &out, &errb); code != 0 {
		t.Fatalf("bridge floor exit = %d, want 0; stderr=%s", code, errb.String())
	}
}
