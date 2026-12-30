package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultMaxAge = 14 * 24 * time.Hour

// mandatoryKinds are hard-enforced in code: editing the inventory cannot drop them.
var mandatoryKinds = []string{"hub-daemon", "workspace-pack"}

// placeholderTargets are aggregate or collapsed targets that name no concrete deployment.
var placeholderTargets = map[string]bool{
	"*": true, "all": true, "fleet": true, "workspace-fleet": true, "flapboard-cli": true,
}

type enumeration struct {
	Source       string `json:"source"`
	EnumeratedAt string `json:"enumerated_at"` // RFC 3339
	Complete     bool   `json:"complete"`
}

type permitted struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Admitted   bool   `json:"admitted"`
	Target     string `json:"target"`
	Capability string `json:"capability"`
	Evidence   string `json:"evidence"`
}

type observation struct {
	DeploymentID       string `json:"deployment_id"`
	Version            string `json:"version"`
	ObservedCapability string `json:"observed_capability"`
	ObservedAt         string `json:"observed_at"` // RFC 3339
}

type inventory struct {
	BridgeCapability     string        `json:"bridge_capability"`
	BridgeMinVersion     string        `json:"bridge_min_version,omitempty"`
	RequiredKinds        []string      `json:"required_kinds"`
	FleetEnumeration     enumeration   `json:"fleet_enumeration"`
	PermittedDeployments []permitted   `json:"permitted_deployments"`
	Observations         []observation `json:"observations"`
}

// roster is an independently exported permitted-deployment list, cross-checked by -permitted.
type roster struct {
	Deployments []rosterEntry `json:"deployments"`
}

type rosterEntry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Admitted bool   `json:"admitted"`
}

// errMalformed marks an input the gate cannot read as an inventory (exit 2).
var errMalformed = errors.New("malformed")

func decodeStrict(path string, v any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w: %v", path, errMalformed, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w: trailing data after JSON document", path, errMalformed)
	}
	return nil
}

func malformed(path, format string, args ...any) error {
	return fmt.Errorf("%s: %w: %s", path, errMalformed, fmt.Sprintf(format, args...))
}

// load reads and validates schema integrity. Every error it returns is malformed input (exit 2).
func load(path string) (inventory, error) {
	var inv inventory
	if err := decodeStrict(path, &inv); err != nil {
		return inv, err
	}
	if inv.BridgeCapability == "" {
		return inv, malformed(path, "bridge_capability is required")
	}
	if inv.BridgeMinVersion != "" {
		if _, ok := parseSemver(inv.BridgeMinVersion); !ok {
			return inv, malformed(path, "bridge_min_version %q is not semver", inv.BridgeMinVersion)
		}
	}
	if len(inv.RequiredKinds) == 0 {
		return inv, malformed(path, "required_kinds is empty; it must declare the required deployment classes")
	}
	seenKind := map[string]bool{}
	for _, k := range inv.RequiredKinds {
		if k == "" || seenKind[k] {
			return inv, malformed(path, "required_kinds has an empty or duplicate kind %q", k)
		}
		seenKind[k] = true
	}
	e := inv.FleetEnumeration
	if e.EnumeratedAt != "" {
		if _, err := time.Parse(time.RFC3339, e.EnumeratedAt); err != nil {
			return inv, malformed(path, "fleet_enumeration.enumerated_at not RFC 3339: %q", e.EnumeratedAt)
		}
	}
	if e.Complete {
		if len(inv.PermittedDeployments) == 0 {
			return inv, malformed(path, "fleet_enumeration complete: true with empty permitted_deployments")
		}
	}
	ids := map[string]bool{}
	for _, d := range inv.PermittedDeployments {
		if d.ID == "" {
			return inv, malformed(path, "permitted deployment with empty id")
		}
		if ids[d.ID] {
			return inv, malformed(path, "duplicate permitted deployment %q", d.ID)
		}
		ids[d.ID] = true
		if d.Kind == "" || d.Capability == "" || d.Evidence == "" {
			return inv, malformed(path, "permitted deployment %q needs kind, capability and evidence", d.ID)
		}
		if d.Target == "" || placeholderTargets[d.Target] || strings.Contains(d.Target, "*") {
			return inv, malformed(path, "permitted deployment %q has an empty or collapsed target %q; name one concrete deployment", d.ID, d.Target)
		}
	}
	obsIDs := map[string]bool{}
	for _, o := range inv.Observations {
		if o.DeploymentID == "" {
			return inv, malformed(path, "observation with empty deployment_id")
		}
		if obsIDs[o.DeploymentID] {
			return inv, malformed(path, "duplicate observation for %q", o.DeploymentID)
		}
		obsIDs[o.DeploymentID] = true
		if _, err := time.Parse(time.RFC3339, o.ObservedAt); err != nil {
			return inv, malformed(path, "observation %q observed_at not RFC 3339: %q", o.DeploymentID, o.ObservedAt)
		}
	}
	return inv, nil
}

func loadRoster(path string) (roster, error) {
	var r roster
	if err := decodeStrict(path, &r); err != nil {
		return r, err
	}
	seen := map[string]bool{}
	for _, d := range r.Deployments {
		if d.ID == "" || d.Kind == "" {
			return r, malformed(path, "roster entry needs id and kind")
		}
		if seen[d.ID] {
			return r, malformed(path, "duplicate roster deployment %q", d.ID)
		}
		seen[d.ID] = true
	}
	return r, nil
}

var semverRe = regexp.MustCompile(`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

type semver struct {
	major, minor, patch int
	pre                 []string
}

func parseSemver(s string) (semver, bool) {
	m := semverRe.FindStringSubmatch(s)
	if m == nil {
		return semver{}, false
	}
	var v semver
	v.major, _ = strconv.Atoi(m[1])
	v.minor, _ = strconv.Atoi(m[2])
	v.patch, _ = strconv.Atoi(m[3])
	if m[4] != "" {
		v.pre = strings.Split(m[4], ".")
	}
	return v, true
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func isNumeric(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// compare orders semantic versions: major, minor, patch, then prerelease where a release outranks
// any prerelease of the same core version. Build metadata is ignored.
func (a semver) compare(b semver) int {
	if c := cmpInt(a.major, b.major); c != 0 {
		return c
	}
	if c := cmpInt(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmpInt(a.patch, b.patch); c != 0 {
		return c
	}
	switch {
	case len(a.pre) == 0 && len(b.pre) == 0:
		return 0
	case len(a.pre) == 0:
		return 1
	case len(b.pre) == 0:
		return -1
	}
	for i := 0; i < len(a.pre) && i < len(b.pre); i++ {
		x, y := a.pre[i], b.pre[i]
		xn, yn := isNumeric(x), isNumeric(y)
		switch {
		case xn && yn:
			xi, _ := strconv.Atoi(x)
			yi, _ := strconv.Atoi(y)
			if c := cmpInt(xi, yi); c != 0 {
				return c
			}
		case xn:
			return -1
		case yn:
			return 1
		case x != y:
			if x < y {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(a.pre), len(b.pre))
}

// observationProblem explains why an observation fails to prove the bridge capability fresh at now,
// or returns "" when it is valid, matching and fresh.
func observationProblem(o observation, bridge string, now time.Time, maxAge time.Duration) string {
	if _, ok := parseSemver(o.Version); !ok {
		return fmt.Sprintf("version %q is not valid semver", o.Version)
	}
	if o.ObservedCapability != bridge {
		return fmt.Sprintf("observed capability %q, want %s", o.ObservedCapability, bridge)
	}
	at, err := time.Parse(time.RFC3339, o.ObservedAt)
	if err != nil {
		return "observed_at not RFC 3339"
	}
	if at.After(now) {
		return "observed_at " + o.ObservedAt + " is in the future"
	}
	if now.Sub(at) > maxAge {
		return "observation stale (observed " + o.ObservedAt + ")"
	}
	return ""
}

// fleetMinimum is the lowest observed writer across admitted deployments: non-bridge capability
// sorts below bridge capability, then by semantic version.
type fleetMinimum struct {
	ID, Kind, Version, Capability string
	bridge                        bool
	ver                           semver
}

func (m fleetMinimum) less(o fleetMinimum) bool {
	if m.bridge != o.bridge {
		return !m.bridge
	}
	if c := m.ver.compare(o.ver); c != 0 {
		return c < 0
	}
	return m.ID < o.ID
}

// minimum returns the fleet minimum writer over admitted deployments with a parseable observation,
// or nil when there is none.
func minimum(inv inventory) *fleetMinimum {
	obs := map[string]observation{}
	for _, o := range inv.Observations {
		obs[o.DeploymentID] = o
	}
	var best *fleetMinimum
	for _, d := range inv.PermittedDeployments {
		o, ok := obs[d.ID]
		if !d.Admitted || !ok {
			continue
		}
		v, ok := parseSemver(o.Version)
		if !ok {
			continue
		}
		cand := fleetMinimum{ID: d.ID, Kind: d.Kind, Version: o.Version, Capability: o.ObservedCapability,
			bridge: o.ObservedCapability == inv.BridgeCapability, ver: v}
		if best == nil || cand.less(*best) {
			best = &cand
		}
	}
	return best
}

// violations returns every reason the inventory (and optional roster) fails the feature gate,
// in a stable order without duplicates.
func violations(inv inventory, ros *roster, now time.Time, maxAge time.Duration) []string {
	var out []string
	seen := map[string]bool{}
	add := func(format string, args ...any) {
		v := fmt.Sprintf(format, args...)
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}

	e := inv.FleetEnumeration
	if !e.Complete {
		add("fleet_enumeration incomplete: complete is false; enumerate the live host and workspace-pack fleet")
	}
	if e.Source == "" {
		add("fleet_enumeration source is empty")
	}
	if at, err := time.Parse(time.RFC3339, e.EnumeratedAt); err != nil {
		add("fleet_enumeration enumerated_at missing or not RFC 3339")
	} else if at.After(now) {
		add("fleet_enumeration enumerated_at %s is in the future", e.EnumeratedAt)
	} else if now.Sub(at) > maxAge {
		add("fleet_enumeration stale (enumerated %s)", e.EnumeratedAt)
	}

	required := append([]string{}, mandatoryKinds...)
	for _, k := range inv.RequiredKinds {
		if !contains(required, k) {
			required = append(required, k)
		}
	}
	admittedByKind := map[string]int{}
	depByID := map[string]permitted{}
	for _, d := range inv.PermittedDeployments {
		depByID[d.ID] = d
		if d.Admitted {
			admittedByKind[d.Kind]++
		}
	}
	for _, k := range required {
		if admittedByKind[k] == 0 {
			add("missing required deployment class %s: no admitted permitted deployment", k)
		}
	}

	obsByID := map[string]observation{}
	for _, o := range inv.Observations {
		obsByID[o.DeploymentID] = o
		if _, ok := depByID[o.DeploymentID]; !ok {
			add("observation references uncatalogued deployment %q", o.DeploymentID)
		}
	}
	obsProblem := func(id string) string {
		o, ok := obsByID[id]
		if !ok {
			return "no observation"
		}
		return observationProblem(o, inv.BridgeCapability, now, maxAge)
	}
	for _, d := range inv.PermittedDeployments {
		if !d.Admitted {
			continue
		}
		if why := obsProblem(d.ID); why != "" {
			add("admitted deployment %s (%s): %s", d.ID, d.Kind, why)
		}
	}

	if ros != nil {
		rosterByID := map[string]rosterEntry{}
		for _, r := range ros.Deployments {
			rosterByID[r.ID] = r
			d, ok := depByID[r.ID]
			switch {
			case !ok:
				add("roster deployment %s (%s) is missing from permitted_deployments", r.ID, r.Kind)
			case d.Kind != r.Kind:
				add("roster deployment %s kind %q mismatches permitted kind %q", r.ID, r.Kind, d.Kind)
			case d.Admitted != r.Admitted:
				add("roster deployment %s admitted=%t mismatches permitted admitted=%t", r.ID, r.Admitted, d.Admitted)
			}
			if r.Admitted {
				if why := obsProblem(r.ID); why != "" {
					add("roster admitted deployment %s: %s", r.ID, why)
				}
			}
		}
		for _, d := range inv.PermittedDeployments {
			if _, ok := rosterByID[d.ID]; d.Admitted && !ok {
				add("admitted deployment %s (%s) is absent from the permitted roster", d.ID, d.Kind)
			}
		}
	}

	m := minimum(inv)
	switch {
	case m == nil:
		add("fleet minimum writer unproven: no admitted deployment has a valid observation")
	case !m.bridge:
		add("fleet minimum writer %s (%s %s) is pre-bridge: observed capability %q, want %s",
			m.ID, m.Kind, m.Version, m.Capability, inv.BridgeCapability)
	case inv.BridgeMinVersion != "":
		floor, _ := parseSemver(inv.BridgeMinVersion)
		if m.ver.compare(floor) < 0 {
			add("fleet minimum writer %s version %s is below bridge_min_version %s", m.ID, m.Version, inv.BridgeMinVersion)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("writer-gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("inventory", "config/release/ticket-writers.json", "ticket writer inventory")
	feature := fs.Bool("feature", false, "feature release: require full fleet coverage with every admitted writer bridge-or-newer")
	permittedPath := fs.String("permitted", "", "independently exported permitted-deployment roster to cross-check (JSON)")
	nowFlag := fs.String("now", "", "RFC 3339 time used for evidence freshness (default: current time)")
	maxAge := fs.Duration("max-age", defaultMaxAge, "maximum age of enumeration and observation evidence")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "writer-gate: unexpected positional arguments:", strings.Join(fs.Args(), " "))
		return 2
	}
	inv, err := load(*path)
	if err != nil {
		fmt.Fprintln(stderr, "writer-gate:", err)
		return 2
	}
	var ros *roster
	if *permittedPath != "" {
		r, err := loadRoster(*permittedPath)
		if err != nil {
			fmt.Fprintln(stderr, "writer-gate: -permitted:", err)
			return 2
		}
		ros = &r
	}
	now := time.Now()
	if *nowFlag != "" {
		if now, err = time.Parse(time.RFC3339, *nowFlag); err != nil {
			fmt.Fprintln(stderr, "writer-gate: -now:", err)
			return 2
		}
	}

	for _, d := range inv.PermittedDeployments {
		state := "admitted"
		if !d.Admitted {
			state = "not-admitted"
		}
		fmt.Fprintf(stdout, "%-24s %-16s %-12s target=%s capability=%s\n", d.ID, d.Kind, state, d.Target, d.Capability)
	}
	if m := minimum(inv); m != nil {
		fmt.Fprintf(stdout, "fleet minimum writer: %s (%s) version %s capability %s\n", m.ID, m.Kind, m.Version, m.Capability)
	}

	if !*feature {
		return 0
	}
	bad := violations(inv, ros, now, *maxAge)
	if len(bad) > 0 {
		fmt.Fprintf(stderr, "writer-gate: feature release refused; %d violation(s):\n", len(bad))
		for _, v := range bad {
			fmt.Fprintln(stderr, "  - "+v)
		}
		return 1
	}
	fmt.Fprintf(stdout, "feature gate: fleet covered and every admitted writer is %s or newer\n", inv.BridgeCapability)
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
