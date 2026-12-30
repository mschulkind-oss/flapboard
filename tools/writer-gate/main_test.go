package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	capV1   = "unknown-frontmatter-preserve/v1"
	capNone = "none"
	now     = "2026-12-21T12:00:00Z"
)

// fixture is a complete, fresh, all-bridge fleet: one hub daemon and one workspace pack.
func fixture() inventory {
	return inventory{
		BridgeCapability: capV1,
		RequiredKinds:    []string{"hub-daemon", "workspace-pack"},
		FleetEnumeration: enumeration{Source: "hub registry + pack roster", EnumeratedAt: "2026-12-21T10:00:00Z", Complete: true},
		PermittedDeployments: []permitted{
			{ID: "hub-1", Kind: "hub-daemon", Admitted: true, Target: "host:hub-1.example", Capability: capV1, Evidence: "hub daemon store writer"},
			{ID: "pack-ws-a", Kind: "workspace-pack", Admitted: true, Target: "workspace:/srv/ws-a", Capability: capV1, Evidence: "workspace pack CLI"},
		},
		Observations: []observation{
			{DeploymentID: "hub-1", Version: "1.3.0", ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"},
			{DeploymentID: "pack-ws-a", Version: "1.3.0", ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"},
		},
	}
}

// gate writes body (a string used verbatim, or a value encoded as JSON) and runs the gate.
func gate(t *testing.T, body any, extra ...string) (int, string, string) {
	t.Helper()
	var raw string
	switch v := body.(type) {
	case string:
		raw = v
	default:
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	p := filepath.Join(t.TempDir(), "inv.json")
	if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	args := append([]string{"-inventory", p, "-now", now}, extra...)
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func writeRoster(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "roster.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func mustExit(t *testing.T, name string, got, want int, stderr string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: exit = %d, want %d; stderr=%s", name, got, want, stderr)
	}
}

func mustContain(t *testing.T, name, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Fatalf("%s: output should contain %q: %s", name, sub, s)
		}
	}
}

func TestCheckedInInventoryBareExitsZero(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-inventory", "../../config/release/ticket-writers.json"}, &out, &errb)
	mustExit(t, "bare checked-in", code, 0, errb.String())
}

func TestCheckedInInventoryFeatureNamesIncompleteFleetAndMissingClasses(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"-inventory", "../../config/release/ticket-writers.json", "-feature"}, &out, &errb)
	mustExit(t, "feature checked-in", code, 1, errb.String())
	mustContain(t, "feature checked-in", errb.String(), "fleet_enumeration", "hub-daemon", "workspace-pack")
}

func TestFeatureAcceptsCompleteFreshFleet(t *testing.T) {
	code, out, errb := gate(t, fixture(), "-feature")
	mustExit(t, "complete fleet", code, 0, errb)
	mustContain(t, "complete fleet", out, "fleet minimum writer", "1.3.0")
}

func TestFeatureRequiresMandatoryClasses(t *testing.T) {
	for _, kind := range []string{"hub-daemon", "workspace-pack"} {
		inv := fixture()
		var kept []permitted
		for _, d := range inv.PermittedDeployments {
			if d.Kind != kind {
				kept = append(kept, d)
			}
		}
		inv.PermittedDeployments = kept
		code, _, errb := gate(t, inv, "-feature")
		mustExit(t, "omitted "+kind, code, 1, errb)
		mustContain(t, "omitted "+kind, errb, "missing required deployment class "+kind)
	}
}

func TestEditingRequiredKindsCannotDropMandatoryClass(t *testing.T) {
	inv := fixture()
	inv.RequiredKinds = []string{"workspace-pack"}
	inv.PermittedDeployments = inv.PermittedDeployments[1:] // hub-daemon removed
	code, _, errb := gate(t, inv, "-feature")
	mustExit(t, "required_kinds drop", code, 1, errb)
	mustContain(t, "required_kinds drop", errb, "missing required deployment class hub-daemon")
}

func TestFeatureRequiresDeclaredRequiredKind(t *testing.T) {
	inv := fixture()
	inv.RequiredKinds = append(inv.RequiredKinds, "ci-runner")
	code, _, errb := gate(t, inv, "-feature")
	mustExit(t, "declared kind", code, 1, errb)
	mustContain(t, "declared kind", errb, "missing required deployment class ci-runner")
}

func TestFeatureRequiresCompleteFreshEnumeration(t *testing.T) {
	cases := map[string]func(*inventory){
		"incomplete": func(i *inventory) { i.FleetEnumeration.Complete = false },
		"no source":  func(i *inventory) { i.FleetEnumeration.Source = "" },
		"stale":      func(i *inventory) { i.FleetEnumeration.EnumeratedAt = "2026-11-01T00:00:00Z" },
		"future":     func(i *inventory) { i.FleetEnumeration.EnumeratedAt = "2026-12-22T00:00:00Z" },
		"no time":    func(i *inventory) { i.FleetEnumeration.EnumeratedAt = "" },
	}
	for name, mutate := range cases {
		inv := fixture()
		mutate(&inv)
		code, _, errb := gate(t, inv, "-feature")
		mustExit(t, name, code, 1, errb)
		mustContain(t, name, errb, "fleet_enumeration")
	}
}

func TestFeatureMaxAgeGovernsEnumerationFreshness(t *testing.T) {
	inv := fixture()
	inv.FleetEnumeration.EnumeratedAt = "2026-12-01T00:00:00Z"
	code, _, errb := gate(t, inv, "-feature", "-max-age", "1000h")
	mustExit(t, "generous max-age", code, 0, errb)
	code, _, errb = gate(t, inv, "-feature", "-max-age", "24h")
	mustExit(t, "tight max-age", code, 1, errb)
}

func TestFeatureRequiresFreshBridgeObservationPerAdmittedDeployment(t *testing.T) {
	cases := map[string]func(*inventory){
		"no observation": func(i *inventory) { i.Observations = i.Observations[1:] },
		"stale": func(i *inventory) {
			i.Observations[0].ObservedAt = "2026-11-01T00:00:00Z"
		},
		"future": func(i *inventory) {
			i.Observations[0].ObservedAt = "2026-12-22T00:00:00Z"
		},
		"pre-bridge capability": func(i *inventory) {
			i.Observations[0].ObservedCapability = capNone
		},
		"bad semver": func(i *inventory) {
			i.Observations[0].Version = "latest"
		},
		"empty version": func(i *inventory) {
			i.Observations[0].Version = ""
		},
	}
	for name, mutate := range cases {
		inv := fixture()
		mutate(&inv)
		code, _, errb := gate(t, inv, "-feature")
		mustExit(t, name, code, 1, errb)
		mustContain(t, name, errb, "admitted deployment")
	}
}

func TestUncatalogedObservationRefused(t *testing.T) {
	inv := fixture()
	inv.Observations = append(inv.Observations, observation{DeploymentID: "ghost", Version: "1.3.0",
		ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"})
	code, _, errb := gate(t, inv, "-feature")
	mustExit(t, "uncatalogued", code, 1, errb)
	mustContain(t, "uncatalogued", errb, `uncatalogued deployment "ghost"`)
}

func TestCollapsedPlaceholderTargetsAreMalformed(t *testing.T) {
	for _, target := range []string{"", "*", "all", "fleet", "workspace-fleet", "flapboard-cli", "packs/*"} {
		inv := fixture()
		inv.PermittedDeployments[1].Target = target
		code, _, errb := gate(t, inv)
		mustExit(t, "target "+target, code, 2, errb)
	}
}

func TestRetiredWriterDoesNotBlockFeature(t *testing.T) {
	inv := fixture()
	inv.PermittedDeployments = append(inv.PermittedDeployments, permitted{ID: "pack-retired", Kind: "workspace-pack",
		Admitted: false, Target: "workspace:/srv/retired", Capability: capNone, Evidence: "decommissioned pack"})
	code, _, errb := gate(t, inv, "-feature")
	mustExit(t, "retired", code, 0, errb)
}

func TestMultiWorkspaceSkewPreBridgePackSetsMinimumAndBlocks(t *testing.T) {
	inv := fixture()
	inv.PermittedDeployments = append(inv.PermittedDeployments, permitted{ID: "pack-ws-old", Kind: "workspace-pack",
		Admitted: true, Target: "workspace:/srv/ws-old", Capability: capV1, Evidence: "pack still on pre-bridge CLI"})
	inv.Observations = append(inv.Observations, observation{DeploymentID: "pack-ws-old", Version: "0.9.0",
		ObservedCapability: capNone, ObservedAt: "2026-12-20T00:00:00Z"})
	code, out, errb := gate(t, inv, "-feature")
	mustExit(t, "skew", code, 1, errb)
	mustContain(t, "skew", errb, "fleet minimum writer pack-ws-old", "pre-bridge")
	mustContain(t, "skew stdout", out, "fleet minimum writer: pack-ws-old")
}

func TestFleetMinimumOrdersVersionsWithinBridgeTier(t *testing.T) {
	inv := fixture()
	inv.PermittedDeployments = append(inv.PermittedDeployments,
		permitted{ID: "pack-ws-b", Kind: "workspace-pack", Admitted: true, Target: "workspace:/srv/ws-b", Capability: capV1, Evidence: "pack b"},
		permitted{ID: "pack-ws-c", Kind: "workspace-pack", Admitted: true, Target: "workspace:/srv/ws-c", Capability: capV1, Evidence: "pack c"})
	inv.Observations[1].Version = "1.10.0"
	inv.Observations = append(inv.Observations,
		observation{DeploymentID: "pack-ws-b", Version: "1.2.0-rc.1", ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"},
		observation{DeploymentID: "pack-ws-c", Version: "1.2.0", ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"})
	code, out, errb := gate(t, inv, "-feature")
	mustExit(t, "ordering", code, 0, errb)
	mustContain(t, "ordering", out, "fleet minimum writer: pack-ws-b (workspace-pack) version 1.2.0-rc.1")
}

func TestBridgeMinVersionEnforced(t *testing.T) {
	inv := fixture()
	inv.BridgeMinVersion = "1.5.0"
	code, _, errb := gate(t, inv, "-feature")
	mustExit(t, "below floor", code, 1, errb)
	mustContain(t, "below floor", errb, "below bridge_min_version 1.5.0")

	inv.BridgeMinVersion = "1.3.0"
	code, _, errb = gate(t, inv, "-feature")
	mustExit(t, "at floor", code, 0, errb)
}

func TestBridgeMinVersionMustBeSemver(t *testing.T) {
	inv := fixture()
	inv.BridgeMinVersion = "soon"
	code, _, errb := gate(t, inv)
	mustExit(t, "bad floor", code, 2, errb)
}

func TestPermittedRosterCrossCheck(t *testing.T) {
	base := `{"deployments":[
		{"id":"hub-1","kind":"hub-daemon","admitted":true},
		{"id":"pack-ws-a","kind":"workspace-pack","admitted":true}]}`
	cases := map[string]struct {
		roster string
		want   int
		name   string
	}{
		"matching":          {base, 0, ""},
		"missing in inv":    {`{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":true},{"id":"pack-ws-a","kind":"workspace-pack","admitted":true},{"id":"pack-ws-x","kind":"workspace-pack","admitted":true}]}`, 1, "pack-ws-x"},
		"kind mismatch":     {`{"deployments":[{"id":"hub-1","kind":"workspace-pack","admitted":true},{"id":"pack-ws-a","kind":"workspace-pack","admitted":true}]}`, 1, "kind"},
		"admitted mismatch": {`{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":false},{"id":"pack-ws-a","kind":"workspace-pack","admitted":true}]}`, 1, "admitted=false"},
		"admitted absent":   {`{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":true}]}`, 1, "pack-ws-a"},
	}
	for name, c := range cases {
		p := writeRoster(t, c.roster)
		code, _, errb := gate(t, fixture(), "-feature", "-permitted", p)
		mustExit(t, name, code, c.want, errb)
		if c.name != "" {
			mustContain(t, name, errb, c.name)
		}
	}
}

func TestPermittedRosterAdmittedNeedsFreshObservation(t *testing.T) {
	inv := fixture()
	inv.Observations = inv.Observations[:1] // pack-ws-a has no observation
	p := writeRoster(t, `{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":true},{"id":"pack-ws-a","kind":"workspace-pack","admitted":true}]}`)
	code, _, errb := gate(t, inv, "-feature", "-permitted", p)
	mustExit(t, "roster observation", code, 1, errb)
	mustContain(t, "roster observation", errb, "pack-ws-a")
}

func TestMalformedRosterExitsTwo(t *testing.T) {
	for name, body := range map[string]string{
		"bad json":      `{"deployments":[`,
		"unknown field": `{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":true,"x":1}]}`,
		"duplicate":     `{"deployments":[{"id":"hub-1","kind":"hub-daemon","admitted":true},{"id":"hub-1","kind":"hub-daemon","admitted":true}]}`,
		"no id":         `{"deployments":[{"kind":"hub-daemon","admitted":true}]}`,
	} {
		p := writeRoster(t, body)
		code, _, errb := gate(t, fixture(), "-feature", "-permitted", p)
		mustExit(t, name, code, 2, errb)
	}
}

func TestMalformedInventoriesExitTwo(t *testing.T) {
	ok := fixture()
	cases := map[string]any{
		"bad json":            `{"bridge_capability":`,
		"trailing data":       `{"bridge_capability":"x","required_kinds":["hub-daemon"]} {}`,
		"unknown field":       `{"bridge_capability":"` + capV1 + `","required_kinds":["hub-daemon"],"bogus":1}`,
		"unknown deployment":  `{"bridge_capability":"` + capV1 + `","required_kinds":["hub-daemon"],"permitted_deployments":[{"id":"h","kind":"hub-daemon","admitted":true,"target":"t","capability":"c","evidence":"e","extra":1}]}`,
		"no capability":       `{"required_kinds":["hub-daemon"]}`,
		"empty required":      withRequired(ok, []string{}),
		"nil required":        withRequired(ok, nil),
		"empty required kind": withRequired(ok, []string{""}),
		"duplicate deployment": func() inventory {
			i := fixture()
			i.PermittedDeployments = append(i.PermittedDeployments, i.PermittedDeployments[0])
			return i
		}(),
		"duplicate observation": func() inventory {
			i := fixture()
			i.Observations = append(i.Observations, i.Observations[0])
			return i
		}(),
		"complete with no deployments": func() inventory {
			i := fixture()
			i.PermittedDeployments = nil
			i.Observations = nil
			return i
		}(),
		"bad enumerated_at": func() inventory {
			i := fixture()
			i.FleetEnumeration.EnumeratedAt = "yesterday"
			return i
		}(),
		"bad observed_at": func() inventory {
			i := fixture()
			i.Observations[0].ObservedAt = "yesterday"
			return i
		}(),
		"empty observation id": func() inventory {
			i := fixture()
			i.Observations[0].DeploymentID = ""
			return i
		}(),
		"empty deployment id": func() inventory {
			i := fixture()
			i.PermittedDeployments[0].ID = ""
			return i
		}(),
	}
	for name, body := range cases {
		code, _, errb := gate(t, body, "-feature")
		mustExit(t, name, code, 2, errb)
	}
}

func withRequired(i inventory, kinds []string) inventory {
	i.RequiredKinds = kinds
	return i
}

func TestBareGateAcceptsIncompleteSchemaWithUnobservedFleet(t *testing.T) {
	inv := fixture()
	inv.FleetEnumeration = enumeration{Source: "", EnumeratedAt: "", Complete: false}
	inv.Observations = nil
	code, _, errb := gate(t, inv)
	mustExit(t, "bare incomplete", code, 0, errb)
}

func TestBareGateIgnoresUncataloguedObservation(t *testing.T) {
	inv := fixture()
	inv.Observations = append(inv.Observations, observation{DeploymentID: "ghost", Version: "1.0.0",
		ObservedCapability: capV1, ObservedAt: "2026-12-20T00:00:00Z"})
	code, _, errb := gate(t, inv)
	mustExit(t, "bare uncatalogued", code, 0, errb)
}

func TestSemverOrdering(t *testing.T) {
	ordered := []string{"0.9.0", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-rc.1", "1.0.0", "1.2.0", "1.10.0", "2.0.0"}
	for i := 0; i < len(ordered)-1; i++ {
		a, ok1 := parseSemver(ordered[i])
		b, ok2 := parseSemver(ordered[i+1])
		if !ok1 || !ok2 {
			t.Fatalf("parse failed for %q or %q", ordered[i], ordered[i+1])
		}
		if a.compare(b) >= 0 || b.compare(a) <= 0 {
			t.Fatalf("%s should sort below %s", ordered[i], ordered[i+1])
		}
	}
	for _, bad := range []string{"", "1.2", "01.2.3", "latest", "1.2.3-"} {
		if _, ok := parseSemver(bad); ok {
			t.Fatalf("%q should not parse as semver", bad)
		}
	}
}

func TestRejectPositionalArguments(t *testing.T) {
	for _, args := range [][]string{{"unexpected"}, {"unexpected", "-feature"}, {"--", "unexpected"}} {
		var out, errb bytes.Buffer
		if code := run(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "unexpected positional arguments") {
			t.Fatalf("%q: code=%d stderr=%s", args, code, errb.String())
		}
	}
}
