package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestCLIPolicyExplainAndRules(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha"},
		Tokens: []config.TokenEntry{
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
		},
		Policy: model.PolicyConfig{
			TrustedAuthors: []string{"alice"},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Help output.
	var out, errBuf bytes.Buffer
	if code := Run([]string{"policy"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy help exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "flapboard policy <explain|rules>") {
		t.Fatalf("unexpected help output: %s", out.String())
	}

	// Missing --action returns non-zero.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "explain", "--url", ts.URL, "--token", "tok-alpha"}, nil, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit when --action is missing")
	}

	// policy explain --json.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{
		"policy", "explain",
		"--url", ts.URL, "--token", "tok-alpha",
		"--action", "gate:build", "--project", "alpha",
		"--kind", "feature", "--provenance", "github:issue", "--trust", "untrusted",
		"--json",
	}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy explain --json exit = %d, stderr=%s", code, errBuf.String())
	}
	var explainResp policyExplainPayload
	if err := json.Unmarshal(out.Bytes(), &explainResp); err != nil {
		t.Fatalf("decode policy explain JSON: %v\n%s", err, out.String())
	}
	if explainResp.Principal.ID != "project:alpha" || explainResp.Decision.Effect != policy.EffectRequireHuman || explainResp.Decision.Allowed {
		t.Fatalf("unexpected explain payload: %+v", explainResp)
	}

	// policy explain human-readable.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{
		"policy", "explain",
		"--url", ts.URL, "--token", "tok-alpha",
		"--action", "ticket:file", "--project", "alpha",
	}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy explain exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "effect:    allow (allowed=true)") {
		t.Fatalf("unexpected explain output:\n%s", out.String())
	}

	// policy rules --json and text.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "rules", "--url", ts.URL, "--token", "tok-alpha", "--json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy rules --json exit = %d, stderr=%s", code, errBuf.String())
	}
	var rulesResp policyRulesPayload
	if err := json.Unmarshal(out.Bytes(), &rulesResp); err != nil {
		t.Fatalf("decode policy rules JSON: %v\n%s", err, out.String())
	}
	if rulesResp.Principal.ID != "project:alpha" || len(rulesResp.Rules) == 0 {
		t.Fatalf("unexpected rules payload: %+v", rulesResp)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "rules", "--url", ts.URL, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy rules text exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "principal: project:alpha") || !strings.Contains(out.String(), "auto_build_kinds=[bug]") {
		t.Fatalf("unexpected rules text output:\n%s", out.String())
	}
}

func TestCLIPolicyExplainReadVisibilityFlags(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha"},
		Tokens: []config.TokenEntry{
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	var out, errBuf bytes.Buffer
	args := []string{"policy", "explain", "--action", "read", "--project", "alpha", "--visibility", "peers", "--boundary", "oss", "--audience", "agents,ops", "--url", ts.URL, "--token", "tok-alpha", "--json"}
	if code := Run(args, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy explain read exit = %d stderr=%s", code, errBuf.String())
	}
	var resp struct {
		Resource struct {
			Visibility     string   `json:"visibility"`
			TargetBoundary string   `json:"target_boundary"`
			AudienceTags   []string `json:"audience_tags"`
		} `json:"resource"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	if resp.Resource.Visibility != "peers" || resp.Resource.TargetBoundary != "oss" || strings.Join(resp.Resource.AudienceTags, ",") != "agents,ops" {
		t.Fatalf("resource echo = %+v\n%s", resp.Resource, out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "explain", "--action", "discover", "--project", "alpha", "--visibility", "public", "--url", ts.URL, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy explain discover exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "visibility=public") {
		t.Fatalf("text output missing visibility: %s", out.String())
	}
}

func TestCLIPolicyExplainShowsBindings(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha"},
		Tokens: []config.TokenEntry{
			{Name: "rep", Value: "tok-rep", Bindings: []model.ProjectBinding{{Project: "alpha", Role: "reporter"}}},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	var out, errBuf bytes.Buffer
	if code := Run([]string{"policy", "explain", "--url", ts.URL, "--token", "tok-rep", "--action", "ticket:file", "--project", "alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("explain exit = %d, stderr=%s", code, errBuf.String())
	}
	for _, want := range []string{
		"principal: participant:rep",
		"bindings:  alpha:reporter",
		"participant: participant:rep",
		"binding:   alpha:reporter",
		"effect:    allow (allowed=true)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("explain output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "rules", "--url", ts.URL, "--token", "tok-rep"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("rules exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "bindings:  alpha:reporter") {
		t.Fatalf("rules output missing bindings:\n%s", out.String())
	}
}

func TestCLIPolicyVerifyDefectAndExternalDefaults(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha"},
		Tokens: []config.TokenEntry{
			{Name: "qa", Value: "tok-qa", Project: "alpha", DefectVerifier: true},
			{Name: "bot", Value: "tok-bot", Project: "alpha"},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "github", Kind: "bug", Title: "Crash",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/a#9", Kind: "issue", State: "open"},
		Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/a#9",
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	var out, errBuf bytes.Buffer
	// A token without defect_verifier is refused.
	if code := Run([]string{"policy", "verify-defect", tk.ID, "--expected", "no crash", "--reproduction", "run twice",
		"--url", ts.URL, "--token", "tok-bot"}, nil, &out, &errBuf); code == 0 {
		t.Fatalf("verify-defect by non-verifier token must fail; stdout=%s", out.String())
	}

	// A verifier token records the attestation.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "verify-defect", tk.ID, "--expected", "no crash", "--reproduction", "run twice",
		"--url", ts.URL, "--token", "tok-qa"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("verify-defect exit = %d, stderr=%s", code, errBuf.String())
	}
	if rec, err := h.GetDefectVerification(tk.ID); err != nil || rec == nil || rec.Reproduction != "run twice" {
		t.Fatalf("record after verify-defect = %+v, %v", rec, err)
	}

	// Explain by ticket reports defect_verified from the canonical record.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "explain", "--url", ts.URL, "--token", "tok-qa",
		"--action", "gate:build", "--ticket", tk.ID}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy explain exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "defect_verified=true") {
		t.Fatalf("explain output must show defect_verified=true:\n%s", out.String())
	}

	// Rules text shows the effective external_defaults.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "rules", "--url", ts.URL, "--token", "tok-qa"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("policy rules exit = %d, stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "external_defaults: consider=") {
		t.Fatalf("rules output must include external_defaults:\n%s", out.String())
	}

	// Clear removes the record.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"policy", "verify-defect", tk.ID, "--clear",
		"--url", ts.URL, "--token", "tok-qa"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("verify-defect --clear exit = %d, stderr=%s", code, errBuf.String())
	}
	if rec, _ := h.GetDefectVerification(tk.ID); rec != nil {
		t.Fatalf("record should be cleared, got %+v", rec)
	}
}
