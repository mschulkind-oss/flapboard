package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func bindingPrincipal(t *testing.T, bindings ...model.ProjectBinding) Principal {
	t.Helper()
	tok := config.ResolvedToken{Name: "pair", Bindings: bindings}
	for _, b := range bindings {
		tok.Projects = append(tok.Projects, b.Project)
	}
	return PrincipalFromToken(tok, "")
}

func TestBindingPairsIndependentOfOrderAndProject(t *testing.T) {
	ctx := context.Background()
	alphaMaint := model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer}
	betaRep := model.ProjectBinding{Project: "beta", Role: model.RoleReporter}
	eng := NewEngine(model.PolicyConfig{}, nil)

	p1 := bindingPrincipal(t, alphaMaint, betaRep)
	p2 := bindingPrincipal(t, betaRep, alphaMaint)
	if p1.ID != "participant:pair" || p1.Kind != PrincipalParticipant {
		t.Fatalf("participant identity wrong: %+v", p1)
	}

	cases := []struct {
		action, project string
		want            bool
	}{
		{ActionTicketUpdate, "alpha", true},
		{ActionTicketMove, "alpha", true},
		{ActionRoadmapSync, "alpha", true},
		{ActionTicketFile, "beta", true},
		{ActionTicketComment, "beta", true},
		{ActionTicketUpdate, "beta", false},
		{ActionTicketMove, "beta", false},
		{ActionRoadmapSync, "beta", false},
		{ActionTicketFile, "gamma", false},
	}
	for _, tc := range cases {
		for _, p := range []Principal{p1, p2} {
			d := eng.Evaluate(ctx, Request{Principal: p, Action: tc.action, Resource: Resource{Project: tc.project}})
			if d.Allowed != tc.want {
				t.Fatalf("%s on %s: allowed=%v want %v (%+v)", tc.action, tc.project, d.Allowed, tc.want, d)
			}
			if d.Participant != "participant:pair" {
				t.Fatalf("participant = %q, want participant:pair", d.Participant)
			}
		}
	}
}

func TestBindingSelectorsNeverApplyAcrossProjects(t *testing.T) {
	ctx := context.Background()
	p := bindingPrincipal(t, model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer})
	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "beta-binding", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{ActionTicketUpdate}, Projects: []string{"beta"}, Effect: "allow"},
			{ID: "beta-role", Principals: []string{"role:maintainer"}, Actions: []string{ActionTicketMove}, Projects: []string{"beta"}, Effect: "allow"},
		},
	}, nil)
	for _, a := range []string{ActionTicketUpdate, ActionTicketMove} {
		d := eng.Evaluate(ctx, Request{Principal: p, Action: a, Resource: Resource{Project: "beta"}})
		if d.Allowed {
			t.Fatalf("%s on beta must not inherit alpha:maintainer: %+v", a, d)
		}
	}
	d := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketUpdate, Resource: Resource{Project: "alpha"}})
	if !d.Allowed || d.RelevantBinding == nil || d.RelevantBinding.Key() != "alpha:maintainer" {
		t.Fatalf("alpha update should cite alpha:maintainer: %+v", d)
	}
}

func TestBindingExplicitForbidStillWins(t *testing.T) {
	ctx := context.Background()
	p := bindingPrincipal(t, model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer})
	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "no-update", Principals: []string{"role:maintainer"}, Actions: []string{ActionTicketUpdate}, Projects: []string{"alpha"}, Effect: "forbid"},
		},
	}, nil)
	d := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketUpdate, Resource: Resource{Project: "alpha"}})
	if d.Allowed || d.Origin != "config.yaml" {
		t.Fatalf("explicit forbid must win over binding grant: %+v", d)
	}
}

func TestLegacyProjectTokenUnchanged(t *testing.T) {
	ctx := context.Background()
	p := PrincipalFromToken(config.ResolvedToken{Name: "legacy", Projects: []string{"alpha"}}, "")
	if p.ID != "project:alpha" || len(p.Bindings) != 0 {
		t.Fatalf("legacy principal changed: %+v", p)
	}
	eng := NewEngine(model.PolicyConfig{}, nil)
	d := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketComment, Resource: Resource{Project: "alpha"}})
	if !d.Allowed || d.Participant != "" || d.RelevantBinding != nil {
		t.Fatalf("legacy comment should default-allow without binding fields: %+v", d)
	}
}
