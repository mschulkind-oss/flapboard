// Command writer-gate inventories the permitted ticket.md writers and enforces the bridge floor.
//
// Usage: writer-gate [-inventory FILE] [-feature]
//
// Without -feature it prints the inventory and exits 0 when the file is well formed. With -feature
// (the feature release) it exits 1 while any admitted writer lacks the bridge capability, and exits 2
// on malformed input. See docs/reference/release-rollback-unknown-frontmatter.md.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// defaultMaxAge bounds how old a deployed-version observation may be before the feature gate treats
// it as stale. A stale observation proves nothing about what is running now.
const defaultMaxAge = 14 * 24 * time.Hour

type writer struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Admitted   bool   `json:"admitted"`
	Capability string `json:"capability"`
	Evidence   string `json:"evidence"`
	// Deployed records what an operator observed running in production for this writer. The feature
	// gate trusts only this record, never the source-declared capability above.
	Deployed *deployment `json:"deployed,omitempty"`
}

// deployment is an operator observation of the binary a writer actually runs.
type deployment struct {
	Version            string `json:"version"`
	ObservedCapability string `json:"observed_capability"`
	ObservedAt         string `json:"observed_at"` // RFC 3339
}

type inventory struct {
	BridgeCapability string   `json:"bridge_capability"`
	Writers          []writer `json:"writers"`
}

func load(path string) (inventory, error) {
	var inv inventory
	raw, err := os.ReadFile(path)
	if err != nil {
		return inv, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&inv); err != nil {
		return inv, fmt.Errorf("%s: %w", path, err)
	}
	if inv.BridgeCapability == "" {
		return inv, fmt.Errorf("%s: bridge_capability is required", path)
	}
	if len(inv.Writers) == 0 {
		return inv, fmt.Errorf("%s: inventory lists no writers; an empty inventory cannot prove the floor", path)
	}
	seen := map[string]bool{}
	for _, w := range inv.Writers {
		if w.Name == "" {
			return inv, fmt.Errorf("%s: writer with empty name", path)
		}
		if seen[w.Name] {
			return inv, fmt.Errorf("%s: duplicate writer %q", path, w.Name)
		}
		seen[w.Name] = true
	}
	return inv, nil
}

// unproven explains why an admitted writer lacks fresh deployed-version evidence of the bridge
// capability, or returns "" when the evidence is present, matching, and fresh at now.
func unproven(w writer, bridge string, now time.Time, maxAge time.Duration) string {
	if w.Capability != bridge {
		return "declared capability " + w.Capability
	}
	d := w.Deployed
	if d == nil {
		return "no deployed-version evidence"
	}
	if d.Version == "" {
		return "deployed version missing"
	}
	if d.ObservedCapability != bridge {
		return "deployed capability " + d.ObservedCapability
	}
	at, err := time.Parse(time.RFC3339, d.ObservedAt)
	if err != nil {
		return "deployed observed_at not RFC 3339"
	}
	if at.After(now) {
		return "deployed observed_at in the future"
	}
	if now.Sub(at) > maxAge {
		return "deployed evidence stale (observed " + d.ObservedAt + ")"
	}
	return ""
}

// lacking returns admitted writers whose deployed evidence does not prove the bridge capability,
// each with its reason.
func lacking(inv inventory, now time.Time, maxAge time.Duration) []string {
	var out []string
	for _, w := range inv.Writers {
		if !w.Admitted {
			continue
		}
		if why := unproven(w, inv.BridgeCapability, now, maxAge); why != "" {
			out = append(out, w.Name+" ("+why+")")
		}
	}
	return out
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("writer-gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("inventory", "config/release/ticket-writers.json", "ticket writer inventory")
	feature := fs.Bool("feature", false, "feature release: require every admitted writer to be bridge-or-newer")
	nowFlag := fs.String("now", "", "RFC 3339 time used for evidence freshness (default: current time)")
	maxAge := fs.Duration("max-age", defaultMaxAge, "maximum age of deployed-version evidence")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	inv, err := load(*path)
	if err != nil {
		fmt.Fprintln(stderr, "writer-gate:", err)
		return 2
	}
	now := time.Now()
	if *nowFlag != "" {
		if now, err = time.Parse(time.RFC3339, *nowFlag); err != nil {
			fmt.Fprintln(stderr, "writer-gate: -now:", err)
			return 2
		}
	}
	bad := lacking(inv, now, *maxAge)
	for _, w := range inv.Writers {
		state := "admitted"
		if !w.Admitted {
			state = "not-admitted"
		}
		fmt.Fprintf(stdout, "%-16s %-12s %-12s capability=%s\n", w.Name, w.Kind, state, w.Capability)
	}
	if len(bad) > 0 && *feature {
		fmt.Fprintf(stderr, "writer-gate: feature release refused; admitted writers without fresh deployed evidence of %s: %v\n", inv.BridgeCapability, bad)
		return 1
	}
	if len(bad) > 0 {
		fmt.Fprintf(stdout, "bridge floor not proven for %v; bridge-only release may proceed, feature release may not\n", bad)
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
