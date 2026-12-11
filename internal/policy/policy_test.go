package policy

import (
	"context"
	"reflect"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func boolPtr(b bool) *bool { return &b }

func TestPrincipalDerivationNeverTrustsTokenNameAsHuman(t *testing.T) {
	cases := []struct {
		name       string
		tok        config.ResolvedToken
		scope      string
		wantID     string
		wantKind   PrincipalKind
		wantHuman  bool
		wantScopeP string
	}{
		{
			name:      "project scoped token",
			tok:       config.ResolvedToken{Name: "tillr-agent", Projects: []string{"tillr"}},
			wantID:    "project:tillr",
			wantKind:  PrincipalProject,
			wantHuman: false,
		},
		{
			name:       "multi-project token with trusted proxy scope",
			tok:        config.ResolvedToken{Name: "multi", Projects: []string{"tillr", "flapboard"}},
			scope:      "flapboard",
			wantID:     "project:flapboard",
			wantKind:   PrincipalProject,
			wantHuman:  false,
			wantScopeP: "flapboard",
		},
		{
			name:      "out-of-bound proxy scope is ignored",
			tok:       config.ResolvedToken{Name: "tillr-agent", Projects: []string{"tillr"}},
			scope:     "other",
			wantID:    "project:tillr",
			wantKind:  PrincipalProject,
			wantHuman: false,
		},
		{
			name:      "jail token",
			tok:       config.ResolvedToken{Name: "worker", Projects: []string{"flapboard"}, Jail: "lane-1"},
			wantID:    "jail:lane-1",
			wantKind:  PrincipalJail,
			wantHuman: false,
		},
		{
			name:      "poller token",
			tok:       config.ResolvedToken{Name: "github", Kind: "poller"},
			wantID:    "poller:github",
			wantKind:  PrincipalPoller,
			wantHuman: false,
		},
		{
			name:      "token named human is still non-human hub principal",
			tok:       config.ResolvedToken{Name: "human:cookie", Kind: "human"},
			wantID:    "hub:human:cookie",
			wantKind:  PrincipalHub,
			wantHuman: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := PrincipalFromToken(tc.tok, tc.scope)
			if p.ID != tc.wantID {
				t.Fatalf("ID = %q, want %q", p.ID, tc.wantID)
			}
			if p.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q", p.Kind, tc.wantKind)
			}
			if p.IsHuman != tc.wantHuman {
				t.Fatalf("IsHuman = %v, want %v", p.IsHuman, tc.wantHuman)
			}
			if p.ScopeProject != tc.wantScopeP {
				t.Fatalf("ScopeProject = %q, want %q", p.ScopeProject, tc.wantScopeP)
			}
		})
	}

	hp := HumanPrincipal()
	if !hp.IsHuman || hp.Kind != PrincipalHuman || hp.ID != "human:cookie" {
		t.Fatalf("unexpected HumanPrincipal: %+v", hp)
	}
}

func TestEvaluateDefaultDenyAndPrecedence(t *testing.T) {
	ctx := context.Background()
	agent := PrincipalFromToken(config.ResolvedToken{Name: "a", Projects: []string{"alpha"}}, "")
	human := HumanPrincipal()

	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "allow-file", Principals: []string{"*"}, Actions: []string{ActionTicketFile}, Projects: []string{"beta"}, Effect: "allow"},
			{ID: "human-file", Principals: []string{"*"}, Actions: []string{ActionTicketFile}, Projects: []string{"beta"}, Effect: "require_human"},
			{ID: "forbid-file", Principals: []string{"project:alpha", "human:cookie"}, Actions: []string{ActionTicketFile}, Projects: []string{"beta"}, Effect: "forbid"},
		},
	}, nil)

	// Anonymous is always denied.
	anonDec := eng.Evaluate(ctx, Request{Principal: AnonymousPrincipal(), Action: ActionTicketFile, Resource: Resource{Project: "alpha"}})
	if anonDec.Effect != EffectDeny || anonDec.Allowed {
		t.Fatalf("anonymous should be denied, got %+v", anonDec)
	}

	// Unknown action is default-denied even for human.
	unkDec := eng.Evaluate(ctx, Request{Principal: human, Action: "nuke:everything", Resource: Resource{Project: "alpha"}})
	if unkDec.Effect != EffectDeny || unkDec.Allowed || unkDec.Origin != "default" {
		t.Fatalf("unknown action should default-deny, got %+v", unkDec)
	}

	// Forbid > require_human > allow (even for human!).
	for _, p := range []Principal{agent, human} {
		dec := eng.Evaluate(ctx, Request{Principal: p, Action: ActionTicketFile, Resource: Resource{Project: "beta"}})
		if dec.Effect != EffectDeny || dec.Allowed {
			t.Fatalf("forbid must win for %s, got %+v", p.ID, dec)
		}
		if len(dec.MatchedRules) < 3 {
			t.Fatalf("expected all matching rules recorded, got %+v", dec.MatchedRules)
		}
	}
}

func TestEvaluateNxNFilingAndProjectOverrides(t *testing.T) {
	ctx := context.Background()
	alpha := PrincipalFromToken(config.ResolvedToken{Name: "alpha", Projects: []string{"alpha"}}, "")
	gamma := PrincipalFromToken(config.ResolvedToken{Name: "gamma", Projects: []string{"gamma"}}, "")
	human := HumanPrincipal()

	hubCfg := model.PolicyConfig{
		FilingRules: []model.FilingRule{
			{From: "alpha", To: "beta", Effect: "require_human", Reason: "alpha->beta requires human review"},
		},
		TrustedAuthors: []string{"MaintainerAlice"},
	}
	projects := []model.Project{
		{
			Slug: "beta",
			Policy: &model.PolicyConfig{
				FilingRules: []model.FilingRule{
					{From: "gamma", To: "beta", Effect: "forbid", Reason: "beta rejects gamma filings"},
				},
				AutoBuildKinds:       []string{"bug", "docs"},
				RequireHumanApproval: boolPtr(false),
				CloseOnPublish:       "never",
			},
		},
		{
			Slug: "strict",
			Policy: &model.PolicyConfig{
				AutoBuildKinds: []string{}, // empty slice disables auto-build even for bugs
			},
		},
	}

	eng := NewEngine(hubCfg, projects)

	// Default internal N x N filing (alpha -> strict) allows.
	d1 := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionTicketFile, Resource: Resource{Project: "strict"}})
	if d1.Effect != EffectAllow || !d1.Allowed {
		t.Fatalf("default internal filing should allow, got %+v", d1)
	}

	// alpha -> beta requires human.
	d2 := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionTicketFile, Resource: Resource{Project: "beta"}})
	if d2.Effect != EffectRequireHuman || d2.Allowed {
		t.Fatalf("alpha->beta should require_human and deny agent, got %+v", d2)
	}
	d2h := eng.Evaluate(ctx, Request{Principal: human, Action: ActionTicketFile, Resource: Resource{Project: "beta"}})
	if d2h.Effect != EffectAllow || !d2h.Allowed {
		t.Fatalf("From:alpha should not restrict human:cookie, got %+v", d2h)
	}

	// gamma -> beta is forbidden by project.yaml:beta.
	d3 := eng.Evaluate(ctx, Request{Principal: gamma, Action: ActionTicketFile, Resource: Resource{Project: "beta"}})
	if d3.Effect != EffectDeny || d3.Allowed || d3.Origin != "project.yaml:beta" {
		t.Fatalf("gamma->beta should be denied by project.yaml:beta, got %+v", d3)
	}

	// Gate 1 trusted_authors (case-insensitive).
	admitTrusted := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateAdmit,
		Resource:  Resource{Project: "beta", Provenance: "github:issue", Trust: "untrusted", GitHubAuthor: "maintaineralice"},
	})
	if admitTrusted.Effect != EffectAllow || !admitTrusted.Allowed {
		t.Fatalf("trusted author should auto-admit, got %+v", admitTrusted)
	}
	admitUnknown := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateAdmit,
		Resource:  Resource{Project: "beta", Provenance: "github:issue", Trust: "untrusted", GitHubAuthor: "stranger"},
	})
	if admitUnknown.Effect != EffectRequireHuman || admitUnknown.Allowed {
		t.Fatalf("unknown author should require human admit, got %+v", admitUnknown)
	}

	// Gate 3 auto_build_kinds: default [bug], beta [bug, docs], strict [].
	buildDefaultBug := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "alpha", Kind: "bug", Provenance: "github:issue", Trust: "untrusted"},
	})
	if buildDefaultBug.Effect != EffectAllow || !buildDefaultBug.Allowed {
		t.Fatalf("default auto_build_kinds should allow external bug, got %+v", buildDefaultBug)
	}
	buildDefaultFeat := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "alpha", Kind: "feature", Provenance: "github:issue", Trust: "untrusted"},
	})
	if buildDefaultFeat.Effect != EffectRequireHuman || buildDefaultFeat.Allowed {
		t.Fatalf("default auto_build_kinds should require human for feature, got %+v", buildDefaultFeat)
	}
	buildBetaDocs := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "beta", Kind: "docs", Provenance: "github:issue", Trust: "untrusted"},
	})
	if buildBetaDocs.Effect != EffectAllow || !buildBetaDocs.Allowed {
		t.Fatalf("beta auto_build_kinds should allow docs, got %+v", buildBetaDocs)
	}
	buildStrictBug := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "strict", Kind: "bug", Provenance: "github:issue", Trust: "untrusted"},
	})
	if buildStrictBug.Effect != EffectRequireHuman || buildStrictBug.Allowed {
		t.Fatalf("strict empty auto_build_kinds should require human even for bug, got %+v", buildStrictBug)
	}

	// Gate 5 require_human_approval: beta sets false, alpha defaults to true.
	replyAlpha := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionGateReply, Resource: Resource{Project: "alpha"}})
	if replyAlpha.Effect != EffectRequireHuman || replyAlpha.Allowed {
		t.Fatalf("alpha reply should require human, got %+v", replyAlpha)
	}
	replyBeta := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionGateReply, Resource: Resource{Project: "beta"}})
	if replyBeta.Effect != EffectAllow || !replyBeta.Allowed {
		t.Fatalf("beta reply with require_human_approval=false should allow, got %+v", replyBeta)
	}

	// Strictly human-gated actions cannot be bypassed even on beta.
	polApprove := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionPolicyApprove, Resource: Resource{Project: "beta"}})
	if polApprove.Effect != EffectRequireHuman || polApprove.Allowed {
		t.Fatalf("policy:approve must never allow non-human, got %+v", polApprove)
	}
	polApproveHuman := eng.Evaluate(ctx, Request{Principal: human, Action: ActionPolicyApprove, Resource: Resource{Project: "beta"}})
	if polApproveHuman.Effect != EffectRequireHuman || !polApproveHuman.Allowed {
		t.Fatalf("policy:approve should allow human, got %+v", polApproveHuman)
	}

	// Gate 6 close_on_publish: beta sets "never" -> deny even for human.
	closeBeta := eng.Evaluate(ctx, Request{Principal: human, Action: ActionGateCloseExternal, Resource: Resource{Project: "beta"}})
	if closeBeta.Effect != EffectDeny || closeBeta.Allowed {
		t.Fatalf("close_on_publish=never must deny even human, got %+v", closeBeta)
	}
	closeAlpha := eng.Evaluate(ctx, Request{Principal: alpha, Action: ActionGateCloseExternal, Resource: Resource{Project: "alpha"}})
	if closeAlpha.Effect != EffectRequireHuman || closeAlpha.Allowed {
		t.Fatalf("default close_on_publish=ask should require human, got %+v", closeAlpha)
	}
}

func TestRulesForPrincipalOmitsOtherPrincipals(t *testing.T) {
	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "secret-other-jail", Principals: []string{"jail:other"}, Actions: []string{"*"}, Effect: "forbid", Reason: "quarantined jail"},
			{ID: "alpha-rule", Principals: []string{"project:alpha"}, Actions: []string{ActionTicketFile}, Effect: "allow"},
			{ID: "global-rule", Principals: []string{"*"}, Actions: []string{ActionTicketRead}, Effect: "allow"},
		},
	}, nil)

	alpha := PrincipalFromToken(config.ResolvedToken{Name: "alpha", Projects: []string{"alpha"}}, "")
	alphaRules := eng.RulesForPrincipal(alpha, "")
	for _, r := range alphaRules {
		if r.ID == "secret-other-jail" {
			t.Fatalf("alpha should not see rules targeting jail:other")
		}
	}

	humanRules := eng.RulesForPrincipal(HumanPrincipal(), "")
	foundOther := false
	for _, r := range humanRules {
		if r.ID == "secret-other-jail" {
			foundOther = true
		}
	}
	if !foundOther {
		t.Fatalf("human principal should see all rules including secret-other-jail")
	}
}

func TestPropertyForbidAlwaysWins(t *testing.T) {
	ctx := context.Background()
	principals := []Principal{
		HumanPrincipal(),
		PrincipalFromToken(config.ResolvedToken{Name: "p", Projects: []string{"alpha"}}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "j", Projects: []string{"alpha"}, Jail: "j1"}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "g", Kind: "poller"}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "h"}, ""),
	}
	actions := []string{
		ActionTicketFile, ActionTicketRead, ActionGateAdmit,
		ActionGateBuild, ActionGateReply, ActionPolicyApprove,
	}

	for _, p := range principals {
		for _, act := range actions {
			eng := NewEngine(model.PolicyConfig{
				Rules: []model.PolicyRule{
					{ID: "allow-all", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "allow"},
					{ID: "human-all", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "require_human"},
					{ID: "forbid-all", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "forbid"},
				},
			}, nil)
			dec := eng.Evaluate(ctx, Request{Principal: p, Action: act, Resource: Resource{Project: "alpha"}})
			if dec.Effect != EffectDeny || dec.Allowed {
				t.Fatalf("forbid must always win for (%s, %s), got %+v", p.ID, act, dec)
			}
		}
	}
}

func TestPropertyNonHumanNeverSatisfiesHumanGates(t *testing.T) {
	ctx := context.Background()
	nonHumans := []Principal{
		AnonymousPrincipal(),
		PrincipalFromToken(config.ResolvedToken{Name: "human", Projects: []string{"alpha"}}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "j", Projects: []string{"alpha"}, Jail: "j1"}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "poller", Kind: "poller"}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "hub"}, ""),
	}
	humanGated := []Request{
		{Action: ActionPolicyApprove, Resource: Resource{Project: "alpha"}},
		{Action: ActionGitHubEnable, Resource: Resource{Project: "alpha"}},
		{Action: ActionGitHubUpstream, Resource: Resource{Project: "alpha"}},
		{Action: ActionGateReply, Resource: Resource{Project: "alpha"}},
		{Action: ActionGateAdmit, Resource: Resource{Project: "alpha", Provenance: "github:issue", Trust: "untrusted", GitHubAuthor: "stranger"}},
		{Action: ActionGateBuild, Resource: Resource{Project: "alpha", Kind: "feature", Provenance: "github:issue", Trust: "untrusted"}},
	}

	// Even with permissive allow rules in config, non-humans must never satisfy human-gated actions.
	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{ID: "try-allow", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "allow"},
		},
	}, nil)

	for _, p := range nonHumans {
		for _, req := range humanGated {
			req.Principal = p
			dec := eng.Evaluate(ctx, req)
			if dec.Allowed {
				t.Fatalf("non-human %s satisfied human-gated %s: %+v", p.ID, req.Action, dec)
			}
		}
	}
}

func FuzzPolicyEvaluate(f *testing.F) {
	f.Add(uint8(0), "ticket:file", "alpha", "bug", "local:agent", "peer", "alice", "allow")
	f.Add(uint8(1), "gate:build", "beta", "feature", "github:issue", "untrusted", "bob", "require_human")
	f.Add(uint8(2), "policy:approve", "alpha", "task", "human", "trusted", "", "forbid")
	f.Add(uint8(3), "gate:reply", "gamma", "bug", "github:pr", "untrusted", "carol", "deny")
	f.Add(uint8(4), "unknown:action", "", "", "", "", "", "invalid")

	f.Fuzz(func(t *testing.T, pKind uint8, action, project, kind, provenance, trust, author, ruleEffect string) {
		var p Principal
		switch pKind % 6 {
		case 0:
			p = HumanPrincipal()
		case 1:
			p = PrincipalFromToken(config.ResolvedToken{Name: "proj", Projects: []string{"alpha"}}, "")
		case 2:
			p = PrincipalFromToken(config.ResolvedToken{Name: "jail", Projects: []string{"alpha"}, Jail: "lane-1"}, "")
		case 3:
			p = PrincipalFromToken(config.ResolvedToken{Name: "poller", Kind: "poller"}, "")
		case 4:
			p = PrincipalFromToken(config.ResolvedToken{Name: "hub"}, "")
		default:
			p = AnonymousPrincipal()
		}

		eng := NewEngine(model.PolicyConfig{
			Rules: []model.PolicyRule{
				{
					ID:         "fuzz-rule",
					Principals: []string{"*"},
					Actions:    []string{"*"},
					Effect:     ruleEffect,
				},
			},
		}, []model.Project{{Slug: "alpha"}, {Slug: "beta"}})

		req := Request{
			Principal: p,
			Action:    action,
			Resource: Resource{
				Project:      project,
				Kind:         kind,
				Provenance:   provenance,
				Trust:        trust,
				GitHubAuthor: author,
			},
		}

		d1 := eng.Evaluate(context.Background(), req)
		d2 := eng.Evaluate(context.Background(), req)
		if !reflect.DeepEqual(d1, d2) {
			t.Fatalf("non-deterministic decision: %+v vs %+v", d1, d2)
		}

		// Invariant 1: deny/forbid always sets Allowed == false.
		if d1.Effect == EffectDeny && d1.Allowed {
			t.Fatalf("EffectDeny had Allowed=true: %+v", d1)
		}
		if eff, ok := NormalizeEffect(ruleEffect); ok && eff == EffectDeny {
			if d1.Effect != EffectDeny || d1.Allowed {
				t.Fatalf("matching forbid rule did not win: %+v", d1)
			}
		}

		// Invariant 2: no non-human principal can ever satisfy require_human.
		if !p.IsHuman && d1.Effect == EffectRequireHuman && d1.Allowed {
			t.Fatalf("non-human principal %+v satisfied require_human: %+v", p, d1)
		}

		// Invariant 3: anonymous principal is never allowed.
		if p.Kind == PrincipalAnonymous && d1.Allowed {
			t.Fatalf("anonymous principal was allowed: %+v", d1)
		}
	})
}
