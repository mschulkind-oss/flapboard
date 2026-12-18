package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

type policyExplainPayload struct {
	Principal policy.Principal `json:"principal"`
	Action    string           `json:"action"`
	Resource  policy.Resource  `json:"resource"`
	Decision  policy.Decision  `json:"decision"`
}

type policyRulesPayload struct {
	Principal policy.Principal         `json:"principal"`
	Rules     []policy.RuleSummary     `json:"rules"`
	Defaults  policy.EffectiveDefaults `json:"defaults"`
}

func printPolicyUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `usage: flapboard policy <explain|rules> [flags]

Inspect effective policy decisions and rules visible to your principal.

Subcommands:
  explain   Evaluate (Principal, Action, Resource) and explain why it is allowed, human-gated, or denied
  rules     List effective policy rules visible to your caller principal

Examples:
  flapboard policy explain --action ticket:file --project tillr
  flapboard policy explain --action gate:build --ticket FLAP-12 --json
  flapboard policy explain --action read --project flapboard --visibility peers --boundary oss --audience agents
  flapboard policy explain --action discover --project flapboard --json
  flapboard policy rules --project flapboard

Read/discover actions (read, discover) evaluate compartment boundary and item visibility:
  --visibility  public | peers | private (omitted means private, fail closed)
  --boundary    compartment the target project belongs to (default personal)
  --audience    comma-separated audience tags of the item
`)
}

func cmdPolicy(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printPolicyUsage(stdout)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "explain":
		return cmdPolicyExplain(rest, stdout, stderr)
	case "rules":
		return cmdPolicyRules(rest, stdout, stderr)
	case "verify-defect":
		return cmdPolicyVerifyDefect(rest, stdout, stderr)
	case "help", "-h", "--help":
		printPolicyUsage(stdout)
		return nil
	default:
		return fmt.Errorf("unknown policy subcommand %q (expected explain, rules, or verify-defect)", sub)
	}
}

func cmdPolicyExplain(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("policy explain", flag.ContinueOnError)
	fs.SetOutput(stderr)
	action := fs.String("action", "", "action to evaluate (e.g. ticket:file, gate:admit, gate:build, gate:reply, gate:close_external, policy:approve)")
	ticket := fs.String("ticket", "", "optional ticket ID to populate resource context")
	project := fs.String("project", "", "target project slug")
	kind := fs.String("kind", "", "ticket kind (e.g. bug, feature)")
	provenance := fs.String("provenance", "", "provenance (e.g. local:agent, github:issue)")
	trust := fs.String("trust", "", "trust level (trusted, peer, untrusted)")
	author := fs.String("author", "", "GitHub author login for Gate 1 trusted_authors checks")
	visibility := fs.String("visibility", "", "resource visibility tier for read/discover (public, peers, private)")
	boundary := fs.String("boundary", "", "target compartment boundary for read/discover (e.g. oss, personal)")
	audience := fs.String("audience", "", "comma-separated audience tags for read/discover")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy explain --action <act> [--ticket <id>] [--project <slug>] [--kind <k>] [--provenance <p>] [--trust <t>] [--author <a>] [--visibility <v>] [--boundary <b>] [--audience <tags>] [--json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*action) == "" {
		return fmt.Errorf("--action is required (e.g. --action ticket:file or --action gate:build)")
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}

	q := url.Values{}
	q.Set("action", strings.TrimSpace(*action))
	if v := strings.TrimSpace(*ticket); v != "" {
		q.Set("ticket", v)
	}
	if v := strings.TrimSpace(*project); v != "" {
		q.Set("project", v)
	}
	if v := strings.TrimSpace(*kind); v != "" {
		q.Set("kind", v)
	}
	if v := strings.TrimSpace(*provenance); v != "" {
		q.Set("provenance", v)
	}
	if v := strings.TrimSpace(*trust); v != "" {
		q.Set("trust", v)
	}
	if v := strings.TrimSpace(*author); v != "" {
		q.Set("author", v)
	}
	if v := strings.TrimSpace(*visibility); v != "" {
		q.Set("visibility", v)
	}
	if v := strings.TrimSpace(*boundary); v != "" {
		q.Set("boundary", v)
	}
	if v := strings.TrimSpace(*audience); v != "" {
		q.Set("audience", v)
	}

	var resp policyExplainPayload
	if err := c.doJSON(http.MethodGet, "/v1/policy/explain?"+q.Encode(), nil, "", &resp); err != nil {
		return err
	}

	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}

	_, _ = fmt.Fprintf(stdout, "principal: %s (kind=%s, is_human=%v)\n", resp.Principal.ID, resp.Principal.Kind, resp.Principal.IsHuman)
	writeBindings(stdout, resp.Principal.Bindings)
	_, _ = fmt.Fprintf(stdout, "action:    %s\n", resp.Action)
	if resp.Resource.Project != "" || resp.Resource.TicketID != "" {
		_, _ = fmt.Fprintf(stdout, "resource:  project=%s ticket=%s kind=%s provenance=%s trust=%s defect_verified=%v",
			emptyDash(resp.Resource.Project), emptyDash(resp.Resource.TicketID), emptyDash(resp.Resource.Kind),
			emptyDash(resp.Resource.Provenance), emptyDash(resp.Resource.Trust), resp.Resource.DefectVerified)
		if resp.Resource.Visibility != "" {
			_, _ = fmt.Fprintf(stdout, " visibility=%s", resp.Resource.Visibility)
		}
		if resp.Resource.TargetBoundary != "" {
			_, _ = fmt.Fprintf(stdout, " boundary=%s", resp.Resource.TargetBoundary)
		}
		if len(resp.Resource.AudienceTags) > 0 {
			_, _ = fmt.Fprintf(stdout, " audience=%s", strings.Join(resp.Resource.AudienceTags, ","))
		}
		_, _ = fmt.Fprintln(stdout)
	} else if resp.Resource.Visibility != "" || resp.Resource.TargetBoundary != "" || len(resp.Resource.AudienceTags) > 0 {
		_, _ = fmt.Fprintf(stdout, "resource:  visibility=%s boundary=%s audience=%s\n",
			emptyDash(resp.Resource.Visibility), emptyDash(resp.Resource.TargetBoundary), emptyDash(strings.Join(resp.Resource.AudienceTags, ",")))
	}
	_, _ = fmt.Fprintf(stdout, "effect:    %s (allowed=%v)\n", resp.Decision.Effect, resp.Decision.Allowed)
	if resp.Decision.Participant != "" {
		_, _ = fmt.Fprintf(stdout, "participant: %s\n", resp.Decision.Participant)
	}
	if resp.Decision.RelevantBinding != nil {
		_, _ = fmt.Fprintf(stdout, "binding:   %s\n", resp.Decision.RelevantBinding.Key())
	}
	_, _ = fmt.Fprintf(stdout, "origin:    %s\n", resp.Decision.Origin)
	_, _ = fmt.Fprintf(stdout, "rationale: %s\n", resp.Decision.Rationale)
	if resp.Decision.Remedy != "" {
		_, _ = fmt.Fprintf(stdout, "remedy:    %s\n", resp.Decision.Remedy)
	}
	if len(resp.Decision.MatchedRules) > 0 {
		_, _ = fmt.Fprintln(stdout, "matched_rules:")
		for _, m := range resp.Decision.MatchedRules {
			binding := ""
			if m.Binding != "" {
				binding = " [binding=" + m.Binding + "]"
			}
			_, _ = fmt.Fprintf(stdout, "  - %s [%s] (%s): %s%s\n", m.ID, m.Effect, m.Origin, m.Reason, binding)
		}
	}
	return nil
}

// cmdPolicyVerifyDefect records (or with --clear, removes) the hub-side defect verification
// that gate:build's default repair: verified needs. Requires a defect_verifier token.
func cmdPolicyVerifyDefect(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("policy verify-defect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ticket := fs.String("ticket", "", "external ticket ID to verify (alternative to the positional ID)")
	expected := fs.String("expected", "", "expected behavior that the defect violates (required)")
	reproduction := fs.String("reproduction", "", "steps that reproduced the defect (required)")
	fs.StringVar(reproduction, "repro", "", "alias for --reproduction")
	clear := fs.Bool("clear", false, "remove the recorded verification instead")
	jsonOut := fs.Bool("json", false, "output JSON")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy verify-defect <ticket> --expected <text> --reproduction <text> [--clear] [--json]")
		fs.PrintDefaults()
	}
	var positional []string
	rest := args
	for len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	positional = append(positional, fs.Args()...)
	id := strings.TrimSpace(*ticket)
	if len(positional) > 1 {
		return errors.New("expected one ticket ID")
	}
	if len(positional) == 1 {
		if id != "" && id != positional[0] {
			return errors.New("ticket given both positionally and with --ticket")
		}
		id = positional[0]
	}
	if id == "" {
		return errors.New("a ticket ID is required")
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	path := "/v1/tickets/" + url.PathEscape(id) + "/defect-verification"
	if *clear {
		if err := c.doJSON(http.MethodDelete, path, nil, "", nil); err != nil {
			return err
		}
		if *jsonOut {
			return writeIndentedJSON(stdout, map[string]any{"ticket": id, "cleared": true})
		}
		_, _ = fmt.Fprintf(stdout, "cleared defect verification for %s\n", id)
		return nil
	}
	if strings.TrimSpace(*expected) == "" || strings.TrimSpace(*reproduction) == "" {
		return errors.New("--expected and --reproduction are required")
	}
	var resp map[string]any
	body := map[string]string{"expected_behavior": *expected, "reproduction": *reproduction}
	if err := c.doJSON(http.MethodPost, path, body, "", &resp); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "recorded defect verification for %s\n", id)
	return nil
}

func cmdPolicyRules(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("policy rules", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "filter rules to a specific project slug")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy rules [--project <slug>] [--json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}

	path := "/v1/policy/rules"
	if v := strings.TrimSpace(*project); v != "" {
		path += "?project=" + url.QueryEscape(v)
	}

	var resp policyRulesPayload
	if err := c.doJSON(http.MethodGet, path, nil, "", &resp); err != nil {
		return err
	}

	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}

	_, _ = fmt.Fprintf(stdout, "principal: %s (kind=%s, is_human=%v)\n", resp.Principal.ID, resp.Principal.Kind, resp.Principal.IsHuman)
	writeBindings(stdout, resp.Principal.Bindings)
	_, _ = fmt.Fprintf(stdout, "defaults:  auto_build_kinds=%v require_human_approval=%v close_on_publish=%s\n",
		resp.Defaults.AutoBuildKinds, resp.Defaults.RequireHumanApproval, resp.Defaults.CloseOnPublish)
	_, _ = fmt.Fprintf(stdout, "external_defaults: consider=%s repair=%s design=%s\n",
		resp.Defaults.ExternalDefaults.Consider, resp.Defaults.ExternalDefaults.Repair, resp.Defaults.ExternalDefaults.Design)
	if len(resp.Rules) == 0 {
		_, _ = fmt.Fprintln(stdout, "rules:     (none)")
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "rules (%d):\n", len(resp.Rules))
	for _, r := range resp.Rules {
		_, _ = fmt.Fprintf(stdout, "  - %-26s effect=%-13s origin=%-20s source=%s", r.ID, r.Effect, r.Origin, r.Source)
		if r.Reason != "" {
			_, _ = fmt.Fprintf(stdout, " — %s", r.Reason)
		}
		_, _ = fmt.Fprintln(stdout)
	}
	return nil
}

// writeBindings prints the principal's approved (project, role) bindings, if any.
func writeBindings(stdout io.Writer, bindings []model.ProjectBinding) {
	if len(bindings) == 0 {
		return
	}
	keys := make([]string, 0, len(bindings))
	for _, b := range bindings {
		keys = append(keys, b.Key())
	}
	_, _ = fmt.Fprintf(stdout, "bindings:  %s\n", strings.Join(keys, ", "))
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
