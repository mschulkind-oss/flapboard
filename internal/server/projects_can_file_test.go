package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// TestProjectsCanFileFilter proves GET /v1/projects?can_file=true filters discoverable projects by
// actual ticket:file authorization (matching POST /v1/tickets for the same credentials), leaves the
// unfiltered response unchanged, and rejects invalid values.
func TestProjectsCanFileFilter(t *testing.T) {
	t.Parallel()
	ts, srv, _ := newPolicyTestServer(t, false)
	// Both alpha and beta are discoverable by this token, but only alpha grants ticket:file.
	srv.tokens = append(srv.tokens, config.ResolvedToken{
		Name:  "alpha-reporter-beta-viewer",
		Value: "tok-mixed",
		Bindings: []model.ProjectBinding{
			{Project: "alpha", Role: model.RoleReporter},
			{Project: "beta", Role: model.RoleViewer},
		},
	})

	get := func(path, token string) (int, map[string]json.RawMessage) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		var body map[string]json.RawMessage
		_ = json.Unmarshal(raw, &body)
		return resp.StatusCode, body
	}
	postTicket := func(project, token string) int {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"project": project,
			"kind":    "bug",
			"title":   "can_file parity probe for " + project,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("POST /v1/tickets (%s): %v", project, err)
		}
		defer func() { _ = resp.Body.Close() }()
		return resp.StatusCode
	}
	slugs := func(raw json.RawMessage) []string {
		var ps []struct {
			Slug string `json:"slug"`
		}
		if err := json.Unmarshal(raw, &ps); err != nil {
			t.Fatalf("decode projects: %v", err)
		}
		out := make([]string, 0, len(ps))
		for _, p := range ps {
			out = append(out, p.Slug)
		}
		return out
	}

	// Unfiltered: no can_file field, and both discoverable projects (alpha and beta) appear.
	code, body := get("/v1/projects", "tok-mixed")
	if code != http.StatusOK {
		t.Fatalf("unfiltered status=%d", code)
	}
	if _, ok := body["can_file"]; ok {
		t.Fatalf("unfiltered response must not carry can_file")
	}
	unfiltered := slugs(body["projects"])
	if !slices.Contains(unfiltered, "alpha") || !slices.Contains(unfiltered, "beta") {
		t.Fatalf("unfiltered discovery must include both alpha and beta, got %v", unfiltered)
	}

	// Filtered: can_file=true omits viewer-only beta and keeps reporter-allowed alpha.
	code, body = get("/v1/projects?can_file=true", "tok-mixed")
	if code != http.StatusOK {
		t.Fatalf("can_file=true status=%d", code)
	}
	if string(body["can_file"]) != "true" {
		t.Fatalf("can_file=true response must carry can_file:true, got %s", body["can_file"])
	}
	got := slugs(body["projects"])
	want := []string{"alpha"}
	if !slices.Equal(got, want) {
		t.Fatalf("can_file=true projects = %v, want %v", got, want)
	}

	// Parity with actual POST /v1/tickets authorization for the exact same credentials.
	if st := postTicket("alpha", "tok-mixed"); st != http.StatusCreated {
		t.Fatalf("POST /v1/tickets into allowed alpha = %d, want 201", st)
	}
	if st := postTicket("beta", "tok-mixed"); st != http.StatusForbidden {
		t.Fatalf("POST /v1/tickets into denied beta = %d, want 403", st)
	}

	// can_file=false matches the unfiltered shape.
	if code, body = get("/v1/projects?can_file=false", "tok-mixed"); code != http.StatusOK || body["can_file"] != nil {
		t.Fatalf("can_file=false must match unfiltered, status=%d body=%v", code, body)
	}

	// Any other value is refused.
	if code, _ = get("/v1/projects?can_file=maybe", "tok-mixed"); code != http.StatusBadRequest {
		t.Fatalf("can_file=maybe status=%d want 400", code)
	}
}

// TestJudgeFilingPredicate exercises judgeFiling directly across binding allow/deny, participant
// and proxy principals, trusted-project narrowing, and legacy tokens with and without
// cross-project filing permission.
func TestJudgeFilingPredicate(t *testing.T) {
	t.Parallel()
	_, srv, _ := newPolicyTestServer(t, true)
	srv.tokens = append(srv.tokens,
		config.ResolvedToken{
			Name:  "bound-bindings",
			Value: "tok-bindings",
			Bindings: []model.ProjectBinding{
				{Project: "alpha", Role: model.RoleReporter},
				{Project: "beta", Role: model.RoleViewer},
			},
		},
		config.ResolvedToken{
			Name:     "legacy-strict",
			Value:    "tok-legacy-strict",
			Projects: []string{"alpha"},
		},
		config.ResolvedToken{
			Name:                  "legacy-cross",
			Value:                 "tok-legacy-cross",
			Projects:              []string{"alpha"},
			AllowCrossProjectFile: true,
		},
		config.ResolvedToken{
			Name:  "proxy-token",
			Value: "tok-proxy",
			Kind:  config.TokenKindProxy,
		},
	)

	withScope := func(req *http.Request, ts tokenScope) *http.Request {
		return req.WithContext(context.WithValue(req.Context(), tokenScopeKey, ts))
	}

	// 1. Binding allow and deny.
	reqBindings := bearerReq("tok-bindings")
	if j := srv.judgeFiling(reqBindings, "alpha"); j.refusalCode != "" || !j.judged || !j.decision.Allowed {
		t.Fatalf("binding alpha:reporter = %+v, want judged allowed", j)
	}
	if j := srv.judgeFiling(reqBindings, "beta"); j.refusalCode != "" || !j.judged || j.decision.Allowed {
		t.Fatalf("binding beta:viewer = %+v, want judged denied", j)
	}

	// 2. Trusted-project narrowing via X-Scope-Project refuses out-of-scope alpha.
	reqScoped := bearerReq("tok-bindings")
	reqScoped.Header.Set("X-Scope-Project", "beta")
	if j := srv.judgeFiling(reqScoped, "alpha"); j.refusalCode != "project_out_of_scope" {
		t.Fatalf("trusted scope beta must refuse alpha with project_out_of_scope, got %+v", j)
	}

	// 3. Proxy principal (X-Caller-Project: alpha) is judged by policy.
	reqProxy := bearerReq("tok-proxy")
	reqProxy.Header.Set("X-Caller-Project", "alpha")
	if j := srv.judgeFiling(reqProxy, "alpha"); j.refusalCode != "" || !j.judged || !j.decision.Allowed {
		t.Fatalf("proxy principal filing into own alpha = %+v, want judged allowed", j)
	}
	reqProxyNarrow := bearerReq("tok-proxy")
	reqProxyNarrow.Header.Set("X-Caller-Project", "alpha")
	reqProxyNarrow.Header.Set("X-Scope-Project", "alpha")
	if j := srv.judgeFiling(reqProxyNarrow, "beta"); j.refusalCode != "project_out_of_scope" {
		t.Fatalf("proxy principal narrowed to alpha must refuse beta with project_out_of_scope, got %+v", j)
	}

	// 4. Participant principal identity & unbound destination denial.
	if j := srv.judgeFiling(reqBindings, "alpha"); j.principal.Kind != policy.PrincipalParticipant {
		t.Fatalf("bindings token principal kind = %q, want %q", j.principal.Kind, policy.PrincipalParticipant)
	}
	if j := srv.judgeFiling(reqBindings, "unlisted-proj"); j.refusalCode != "" || !j.judged || j.decision.Allowed {
		t.Fatalf("participant without binding for unlisted-proj must be judged denied, got %+v", j)
	}

	// 5. Legacy token without cross-project filing: alpha allowed (unjudged), beta refused.
	reqLegacyStrict := withScope(bearerReq("tok-legacy-strict"), tokenScope{
		bound: []string{"alpha"},
	})
	if j := srv.judgeFiling(reqLegacyStrict, "alpha"); j.refusalCode != "" || j.judged || !j.decision.Allowed {
		t.Fatalf("legacy strict alpha = %+v, want unjudged allowed", j)
	}
	if j := srv.judgeFiling(reqLegacyStrict, "beta"); j.refusalCode != "project_out_of_scope" {
		t.Fatalf("legacy strict beta refusalCode = %q, want project_out_of_scope", j.refusalCode)
	}

	// 6. Legacy token with AllowCrossProjectFile: beta is allowed (unjudged).
	reqLegacyCross := withScope(bearerReq("tok-legacy-cross"), tokenScope{
		bound:                 []string{"alpha"},
		allowCrossProjectFile: true,
	})
	if j := srv.judgeFiling(reqLegacyCross, "beta"); j.refusalCode != "" || j.judged || !j.decision.Allowed {
		t.Fatalf("legacy cross-project beta = %+v, want unjudged allowed", j)
	}
}
