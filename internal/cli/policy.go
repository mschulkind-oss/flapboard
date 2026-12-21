package cli

import (
	"encoding/json"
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
  verify-defect    Record (or --clear) a defect verification that repair: verified needs
  triage-complete  Route a triaged ticket through canonical gate:build (building, Gate 3 approval, or stays in investigation)
  request-judgment Ask a human for build or design judgment on a ticket; the request appears in /outbox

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
	case "triage-complete":
		return cmdPolicyTriageComplete(rest, stdout, stderr)
	case "request-judgment":
		return cmdPolicyRequestJudgment(rest, stdout, stderr)
	case "help", "-h", "--help":
		printPolicyUsage(stdout)
		return nil
	default:
		return fmt.Errorf("unknown policy subcommand %q (expected explain, rules, verify-defect, triage-complete, or request-judgment)", sub)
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
	designApproved := fs.Bool("design-approved", false, "hypothetical query: assume a human approved design judgment (ignored with --ticket)")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy explain --action <act> [--ticket <id>] [--project <slug>] [--kind <k>] [--provenance <p>] [--trust <t>] [--author <a>] [--visibility <v>] [--boundary <b>] [--audience <tags>] [--design-approved] [--json]")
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
	// Only a hypothetical (no --ticket) query may assert design approval; the hub ignores the
	// parameter when a ticket is named, so approval always comes from the canonical sidecar.
	if *designApproved && strings.TrimSpace(*ticket) == "" {
		q.Set("design_approved", "true")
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

// triageCompleteResponse is the 200 body of POST /v1/tickets/{id}/triage-complete.
type triageCompleteResponse struct {
	Ticket struct {
		ID        string `json:"id"`
		DisplayID string `json:"display_id"`
	} `json:"ticket"`
	Decision       policy.Decision `json:"decision"`
	FromLifecycle  string          `json:"from_lifecycle"`
	ToLifecycle    string          `json:"to_lifecycle"`
	LifecycleEvent string          `json:"lifecycle_event"`
}

// cmdPolicyTriageComplete asks the hub to route a triaged external ticket through canonical gate:build.
// The hub decides the outcome; the CLI sends only {} and never supplies policy overrides.
func cmdPolicyTriageComplete(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("policy triage-complete", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ticket := fs.String("ticket", "", "ticket ID to triage (alternative to the positional ID)")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	jsonOut := fs.Bool("json", false, "output JSON")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy triage-complete <ticket> [--ticket <id>] [--as <actor>] [--json]")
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
	c, err := newClientWithStderr(*baseURL, *token, strings.TrimSpace(*actor), stderr)
	if err != nil {
		return err
	}
	path := "/v1/tickets/" + url.PathEscape(id) + "/triage-complete"
	status, raw, err := c.postEmptyJSON(path)
	if err != nil {
		return err
	}

	if status == http.StatusOK {
		var resp triageCompleteResponse
		if err := json.Unmarshal(raw, &resp); err != nil {
			return fmt.Errorf("decode triage-complete response: %w", err)
		}
		if *jsonOut {
			return writeRawIndentedJSON(stdout, raw)
		}
		name := resp.Ticket.DisplayID
		if name == "" {
			name = resp.Ticket.ID
		}
		from := resp.FromLifecycle
		if from == "" {
			from = "(none)"
		}
		_, _ = fmt.Fprintf(stdout, "%s: %s -> %s\n", name, from, resp.ToLifecycle)
		_, _ = fmt.Fprintf(stdout, "rule:   %s (origin %s)\n", matchedRuleIDs(resp.Decision), resp.Decision.Origin)
		if resp.ToLifecycle == "building" {
			_, _ = fmt.Fprintln(stdout, "next:   authorized for build; the ticket is now building")
		} else {
			_, _ = fmt.Fprintln(stdout, "next:   waiting for Gate 3 human approval; approve the build in /outbox")
		}
		return nil
	}

	if status == http.StatusConflict {
		var denied struct {
			Code     string          `json:"code"`
			Error    string          `json:"error"`
			Hint     string          `json:"hint"`
			Decision policy.Decision `json:"decision"`
		}
		if json.Unmarshal(raw, &denied) == nil && denied.Code == "triage_denied" {
			if *jsonOut {
				_ = writeRawIndentedJSON(stdout, raw)
			} else {
				_, _ = fmt.Fprintf(stderr, "triage denied for %s: %s\n", id, denied.Error)
				if denied.Hint != "" {
					_, _ = fmt.Fprintf(stderr, "remedy: %s\n", denied.Hint)
				}
			}
			return fmt.Errorf("triage_denied: %s stays in investigation; nothing was written", id)
		}
	}
	return triageHTTPError(status, raw, "POST "+path)
}

// triageHTTPError maps any other non-2xx response to the same messages doJSON produces, with the
// older-hub bare-404 skew hint.
func triageHTTPError(status int, raw []byte, route string) error {
	var envelope struct {
		Code  string `json:"code"`
		Error string `json:"error"`
		Hint  string `json:"hint,omitempty"`
	}
	se := &httpStatusError{statusCode: status}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Error != "" {
		se.code = envelope.Code
		se.msg = fmt.Sprintf("%s (%d): %s", envelope.Code, status, envelope.Error)
		se.hint = envelope.Hint
	} else {
		se.msg = fmt.Sprintf("HTTP %d: %s", status, strings.TrimSpace(string(raw)))
	}
	if status >= 400 {
		return dedicatedRouteSkewError(se, route)
	}
	return se
}

func matchedRuleIDs(d policy.Decision) string {
	if len(d.MatchedRules) == 0 {
		return "(none)"
	}
	ids := make([]string, 0, len(d.MatchedRules))
	for _, m := range d.MatchedRules {
		ids = append(ids, m.ID)
	}
	return strings.Join(ids, ", ")
}

// postEmptyJSON posts {} and returns the raw status and body, so callers can read structured
// refusals that doJSON would discard.
func (c *apiClient) postEmptyJSON(path string) (int, []byte, error) {
	req, err := http.NewRequest(http.MethodPost, c.baseURL+path, strings.NewReader("{}"))
	if err != nil {
		return 0, nil, err
	}
	c.applyAuthHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	if c.actor != "" {
		req.Header.Set("X-Actor", c.actor)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, raw, nil
}

// writeRawIndentedJSON re-indents a response body without changing its fields.
func writeRawIndentedJSON(w io.Writer, raw []byte) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	return writeIndentedJSON(w, v)
}

// cmdPolicyRequestJudgment posts an agent judgment request for a human to decide in /outbox.
func cmdPolicyRequestJudgment(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("policy request-judgment", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ticket := fs.String("ticket", "", "ticket ID to ask about (alternative to the positional ID)")
	action := fs.String("action", "", "judgment to request: build or design (required)")
	summary := fs.String("summary", "", "what needs a human decision (required)")
	recommendation := fs.String("recommendation", "", "suggested next step (optional)")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	jsonOut := fs.Bool("json", false, "output JSON")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard policy request-judgment <ticket> --action build|design --summary <text> [--recommendation <text>] [--ticket <id>] [--as <actor>] [--json]")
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
	act := strings.TrimSpace(*action)
	if act != "build" && act != "design" {
		return errors.New("--action must be build or design")
	}
	if strings.TrimSpace(*summary) == "" {
		return errors.New("--summary is required")
	}
	if len(strings.TrimSpace(*summary)) > model.MaxBodyBytes {
		return fmt.Errorf("--summary exceeds %d bytes", model.MaxBodyBytes)
	}
	if len(strings.TrimSpace(*recommendation)) > model.MaxBodyBytes {
		return fmt.Errorf("--recommendation exceeds %d bytes", model.MaxBodyBytes)
	}
	c, err := newClientWithStderr(*baseURL, *token, strings.TrimSpace(*actor), stderr)
	if err != nil {
		return err
	}
	path := "/v1/tickets/" + url.PathEscape(id) + "/judgment-requests"
	body := map[string]string{"action": act, "summary": *summary, "recommendation": *recommendation}
	var resp struct {
		JudgmentRequest model.JudgmentRequest `json:"judgment_request"`
	}
	if err := c.doJSON(http.MethodPost, path, body, "", &resp); err != nil {
		return dedicatedRouteSkewError(err, "POST "+path)
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "requested %s judgment %s on %s (pending)\n", act, resp.JudgmentRequest.ID, id)
	if act == "design" {
		_, _ = fmt.Fprintln(stdout, "next: a human reviews it in /outbox under Design Judgment; approving design does not authorize build")
	} else {
		_, _ = fmt.Fprintln(stdout, "next: a human reviews it in /outbox under Gate 3 Build Approval")
	}
	return nil
}
