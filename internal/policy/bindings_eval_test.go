package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func bindingEngine(cfg model.PolicyConfig, boundaries map[string]string) *Engine {
	var projects []model.Project
	for slug, b := range boundaries {
		projects = append(projects, model.Project{Slug: slug, Boundary: b})
	}
	return NewEngine(cfg, projects)
}

func TestPrincipalFromTokenKeepsBindingsOnExplicitKinds(t *testing.T) {
	b := model.ProjectBinding{Project: "alpha", Role: model.RoleReporter}
	for _, kind := range []string{"poller", "bridge", "jail"} {
		tok := config.ResolvedToken{Name: "x", Kind: kind, Projects: []string{"alpha"}, Bindings: []model.ProjectBinding{b}}
		p := PrincipalFromToken(tok, "")
		if len(p.Bindings) != 1 || p.Bindings[0].Key() != "alpha:reporter" {
			t.Fatalf("kind %s dropped bindings: %+v", kind, p)
		}
	}
}

func TestPrincipalFromTokenScopeNarrowsBindingsFailClosed(t *testing.T) {
	tok := config.ResolvedToken{Name: "pair", Bindings: []model.ProjectBinding{
		{Project: "alpha", Role: model.RoleMaintainer},
		{Project: "beta", Role: model.RoleReporter},
	}}
	p := PrincipalFromToken(tok, "beta")
	if len(p.Bindings) != 1 || p.Bindings[0].Key() != "beta:reporter" || p.ScopeProject != "beta" {
		t.Fatalf("scope beta should keep only beta:reporter: %+v", p)
	}
	none := PrincipalFromToken(tok, "gamma")
	if len(none.Bindings) != 0 {
		t.Fatalf("scope without binding must grant nothing: %+v", none.Bindings)
	}
	eng := bindingEngine(model.PolicyConfig{}, map[string]string{"gamma": model.BoundaryPersonal})
	d := eng.Evaluate(context.Background(), Request{Principal: none, Action: ActionTicketComment, Resource: Resource{Project: "gamma"}})
	if d.Allowed {
		t.Fatalf("binding-less scoped principal must be denied: %+v", d)
	}
}

func TestBoundReadCitesRelevantBindingAndIsPerPair(t *testing.T) {
	ctx := context.Background()
	p := bindingPrincipal(t,
		model.ProjectBinding{Project: "alpha", Role: model.RoleViewer},
		model.ProjectBinding{Project: "beta", Role: model.RoleViewer},
	)
	eng := bindingEngine(model.PolicyConfig{}, map[string]string{
		"alpha": model.BoundaryPersonal, "beta": model.BoundaryPersonal, "gamma": model.BoundaryWork,
	})

	d := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "alpha", Visibility: model.VisibilityInternal}})
	if !d.Allowed || d.RelevantBinding == nil || d.RelevantBinding.Key() != "alpha:viewer" {
		t.Fatalf("own-pair read should cite alpha:viewer: %+v", d)
	}

	d = eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "beta", Visibility: model.VisibilityPrivate}})
	if !d.Allowed || d.RelevantBinding == nil || d.RelevantBinding.Key() != "beta:viewer" {
		t.Fatalf("owned-pair read on private target must still be allowed: %+v", d)
	}

	d = eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "gamma", Visibility: model.VisibilityPrivate}})
	if d.Allowed {
		t.Fatalf("cross-project private read must fail closed: %+v", d)
	}

	d = eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketRead, Resource: Resource{Project: "gamma", Visibility: model.VisibilityPublic}})
	if d.Allowed {
		t.Fatalf("cross-compartment read must not be granted by an unrelated pair: %+v", d)
	}
}

func TestBindingPrincipalGetsNoBuiltinGateDefaults(t *testing.T) {
	ctx := context.Background()
	p := bindingPrincipal(t, model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer})
	eng := bindingEngine(model.PolicyConfig{}, map[string]string{"alpha": model.BoundaryPersonal, "beta": model.BoundaryPersonal})
	for _, action := range []string{ActionGateAdmit, ActionGateBuild, ActionGateReply, ActionGateCloseExternal} {
		d := eng.Evaluate(ctx, Request{Principal: p, Action: action, Resource: Resource{Project: "beta"}})
		if d.Allowed {
			t.Fatalf("%s on beta without a beta binding must not be allowed: %+v", action, d)
		}
	}
}

func TestBindingSelectorVisibilityInRulesForPrincipal(t *testing.T) {
	alpha := bindingPrincipal(t, model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer})
	other := bindingPrincipal(t, model.ProjectBinding{Project: "beta", Role: model.RoleReporter})
	eng := bindingEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "alpha-only", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{ActionTicketUpdate}, Effect: "allow"},
			{ID: "maint-role", Principals: []string{"role:maintainer"}, Actions: []string{ActionTicketMove}, Effect: "allow"},
		},
	}, map[string]string{"alpha": model.BoundaryPersonal, "beta": model.BoundaryPersonal})

	has := func(rules []RuleSummary, id string) bool {
		for _, r := range rules {
			if r.ID == id {
				return true
			}
		}
		return false
	}
	ra := eng.RulesForPrincipal(alpha, "")
	if !has(ra, "alpha-only") || !has(ra, "maint-role") {
		t.Fatalf("alpha maintainer should see its selectors: %+v", ra)
	}
	ro := eng.RulesForPrincipal(other, "")
	if has(ro, "alpha-only") || has(ro, "maint-role") {
		t.Fatalf("beta reporter must not see alpha/maintainer selectors: %+v", ro)
	}
}

func TestBindingScopedRuleDoesNotLeakHiddenProjectRules(t *testing.T) {
	p := bindingPrincipal(t, model.ProjectBinding{Project: "alpha", Role: model.RoleViewer})
	eng := bindingEngine(model.PolicyConfig{}, map[string]string{"alpha": model.BoundaryPersonal})
	eng.projects["secret"] = model.Project{Slug: "secret", Policy: &model.PolicyConfig{
		Rules: []model.PolicyRule{{ID: "s", Principals: []string{"role:viewer"}, Effect: "allow"}},
	}}
	for _, r := range eng.RulesForPrincipal(p, "") {
		if r.ID == "s" {
			t.Fatalf("hidden project rule leaked: %+v", r)
		}
	}
}
