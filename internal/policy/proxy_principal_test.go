package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestProxyPrincipalIsNonHumanProjectWithHubReach(t *testing.T) {
	p := PrincipalFromProxy(config.ResolvedToken{Name: "jail-proxy", Kind: "proxy"}, "Alpha", "")
	if p.ID != "project:alpha" || p.Kind != PrincipalProject || p.IsHuman || !p.Proxy {
		t.Fatalf("proxy principal = %+v, want project:alpha non-human proxy", p)
	}
	if len(p.Projects) != 0 || p.ScopeProject != "" {
		t.Fatalf("proxy principal bound projects = %v scope=%q, want unscoped", p.Projects, p.ScopeProject)
	}
	if !isHubLevelPrincipal(p) {
		t.Fatal("proxy principal must have hub-level reach")
	}
	scoped := PrincipalFromProxy(config.ResolvedToken{Name: "jail-proxy", Kind: "proxy"}, "alpha", "beta")
	if scoped.ScopeProject != "beta" {
		t.Fatalf("trusted scope = %q, want beta", scoped.ScopeProject)
	}
}

func TestProxyPrincipalIsNarrowedByPolicyForbid(t *testing.T) {
	ctx := context.Background()
	projects := []model.Project{{Slug: "alpha"}, {Slug: "beta"}}
	cfg := model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "no-alpha-file", Principals: []string{"project:alpha"}, Actions: []string{ActionTicketFile}, Projects: []string{"beta"}, Effect: "forbid"},
	}}
	eng := NewEngine(cfg, projects)
	proxy := PrincipalFromProxy(config.ResolvedToken{Name: "p", Kind: "proxy"}, "alpha", "")
	if dec := eng.Evaluate(ctx, Request{Principal: proxy, Action: ActionTicketFile, Resource: Resource{Project: "beta"}}); dec.Allowed {
		t.Fatalf("policy forbid for project:alpha must deny proxy caller alpha: %+v", dec)
	}
}
