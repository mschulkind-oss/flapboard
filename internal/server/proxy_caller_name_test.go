package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// proxyCallerNameAccepted are workspace basenames PX-D13 accepts, as sent, with no remapping.
var proxyCallerNameAccepted = []string{
	"2fa-service", "foo-2", "throwaway-npm-2026-12-19", "foo_bar", "foo.bar", "my ws",
}

// proxyCallerNameRefused are PX-D13 refusals that a client can transmit in an HTTP header.
var proxyCallerNameRefused = []string{
	".", "..", "..dotfiles", "../etc", "a/b", "a\\b", "a:b", "a@b", "café",
	"foo\tbar", "-foo", ".-foo", "foo-", "foo..bar", "foo  bar", "Not Valid!",
}

func TestNormalizeProxyCallerSlug(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		".dotfiles":                "dotfiles",
		"  .Dotfiles  ":            "dotfiles",
		"My WS":                    "my ws",
		"2fa-service":              "2fa-service",
		".":                        ".",
		"..":                       "..",
		"..dotfiles":               "..dotfiles",
		"":                         "",
		"K":                        "k",
		"foo_bar.baz":              "foo_bar.baz",
		".2fa-service":             "2fa-service",
		"throwaway-npm-2026-12-19": "throwaway-npm-2026-12-19",
	}
	for in, want := range cases {
		if got := normalizeProxyCallerSlug(in); got != want {
			t.Errorf("normalizeProxyCallerSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProxyCallerNameGrammar(t *testing.T) {
	t.Parallel()
	tok := config.ResolvedToken{Kind: "proxy"}
	identity := func(raw string) (string, string) {
		req := httptest.NewRequest(http.MethodGet, "/v1/tickets", nil)
		req.Header.Set("X-Caller-Project", raw)
		caller, code, _ := proxyIdentity(req, tok)
		return caller, code
	}
	for _, name := range proxyCallerNameAccepted {
		if caller, code := identity(name); code != "" || caller != strings.ToLower(name) {
			t.Errorf("identity(%q) = (%q, %q), want accepted", name, caller, code)
		}
	}
	for _, raw := range proxyCallerNameRefused {
		if _, code := identity(raw); code != "invalid_caller_project" {
			t.Errorf("identity(%q) code = %q, want invalid_caller_project", raw, code)
		}
	}
	// Control characters that only a direct caller can send.
	for _, raw := range []string{"foo\nbar", "foo\x00bar", "\x7f"} {
		if _, code := identity(raw); code != "invalid_caller_project" {
			t.Errorf("identity(%q) code = %q, want invalid_caller_project", raw, code)
		}
	}
	// Empty and whitespace-only values keep caller_project_required.
	for _, raw := range []string{"", "   "} {
		if _, code := identity(raw); code != "caller_project_required" {
			t.Errorf("identity(%q) code = %q, want caller_project_required", raw, code)
		}
	}
	// Adoption stays strict: a digit-leading or separator slug is not a project slug.
	for _, slug := range []string{"foo-2", "2fa-service", "foo_bar"} {
		if model.ValidateProjectSlug(slug) == nil {
			t.Errorf("ValidateProjectSlug(%q) accepted, want refused", slug)
		}
	}
}

func TestProxyCallerNameHTTP(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{
		{Name: "proxy", Value: "fb_proxy", Kind: "proxy"},
	}})
	for _, name := range proxyCallerNameAccepted {
		headers := map[string]string{"X-Caller-Project": name}
		code, raw := proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/tickets", "fb_proxy", "", "", headers, map[string]any{
			"project": "alpha", "kind": "bug", "title": "caller name " + name,
		})
		if code != http.StatusCreated {
			t.Errorf("caller %q create = %d, want 201: %s", name, code, raw)
			continue
		}
		if !strings.Contains(string(raw), `"reporter":"project:`+strings.ToLower(name)+`/agent"`) {
			t.Errorf("caller %q reporter not project:%s/agent: %s", name, strings.ToLower(name), raw)
		}
	}
	for _, bad := range proxyCallerNameRefused {
		code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": bad}, nil)
		if code != http.StatusForbidden || !strings.Contains(string(raw), "invalid_caller_project") || !strings.Contains(string(raw), "rename the workspace directory") {
			t.Errorf("caller %q = %d, want 403 invalid_caller_project with rename hint: %s", bad, code, raw)
		}
	}
	// Missing and whitespace-only headers keep their code and hint.
	for _, raw := range []string{"", "   "} {
		code, body := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": raw}, nil)
		if code != http.StatusForbidden || !strings.Contains(string(body), "caller_project_required") || !strings.Contains(string(body), "pack revision") {
			t.Errorf("caller %q = %d, want 403 caller_project_required with pack hint: %s", raw, code, body)
		}
	}
	// A mismatched X-Actor on a digit-leading caller is still refused.
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "project:other/agent", "", map[string]string{"X-Caller-Project": "foo-2"}, nil); code != http.StatusForbidden || !strings.Contains(string(raw), "project_out_of_scope") {
		t.Errorf("foo-2 mismatched actor = %d, want 403 project_out_of_scope: %s", code, raw)
	}
}

func TestProxyCappedCallerNameOutOfScope(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{
		{Name: "proxy", Value: "fb_proxy", Kind: "proxy", Projects: []string{"dotfiles"}},
	}})
	code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": "foo-2"}, nil)
	if code != http.StatusForbidden || !strings.Contains(string(raw), "caller_project_out_of_scope") || !strings.Contains(string(raw), "only the hub owner can widen it") {
		t.Errorf("capped foo-2 = %d, want 403 caller_project_out_of_scope with owner hint: %s", code, raw)
	}
}
