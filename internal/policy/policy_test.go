package policy

import (
	"context"
	"reflect"
	"strings"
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
			// "human" is outside the closed token-kind enum, so it fails closed to anonymous.
			name:      "unknown token kind named human fails closed to anonymous",
			tok:       config.ResolvedToken{Name: "human:cookie", Kind: "human"},
			wantID:    "anonymous",
			wantKind:  PrincipalAnonymous,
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
	if admitUnknown.Effect != EffectAllow || !admitUnknown.Allowed || admitUnknown.Origin != "default" {
		t.Fatalf("unknown author should be admitted for consideration by default, got %+v", admitUnknown)
	}

	// Gate 3 auto_build_kinds: default [bug], beta [bug, docs], strict [].
	buildDefaultBug := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "alpha", Kind: "bug", Provenance: "github:issue", Trust: "untrusted", DefectVerified: true},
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
		Resource:  Resource{Project: "beta", Kind: "docs", Provenance: "github:issue", Trust: "untrusted", DefectVerified: true},
	})
	if buildBetaDocs.Effect != EffectAllow || !buildBetaDocs.Allowed {
		t.Fatalf("beta auto_build_kinds should allow docs, got %+v", buildBetaDocs)
	}
	buildStrictBug := eng.Evaluate(ctx, Request{
		Principal: alpha,
		Action:    ActionGateBuild,
		Resource:  Resource{Project: "strict", Kind: "bug", Provenance: "github:issue", Trust: "untrusted", DefectVerified: true},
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

func TestCompartmentReadAndDiscoverPolicy(t *testing.T) {
	ctx := context.Background()
	workA := PrincipalFromToken(config.ResolvedToken{Name: "work-a", Projects: []string{"work-a"}}, "")
	workB := PrincipalFromToken(config.ResolvedToken{Name: "work-b", Projects: []string{"work-b"}}, "")
	ossProj := PrincipalFromToken(config.ResolvedToken{Name: "oss-p", Projects: []string{"oss-p"}}, "")
	human := HumanPrincipal()

	projects := []model.Project{
		{Slug: "work-a", Boundary: model.BoundaryWork},
		{Slug: "work-b", Boundary: model.BoundaryWork},
		{Slug: "oss-p", Boundary: model.BoundaryOSS},
		{Slug: "personal-p"}, // defaults to personal
	}

	// Configure work -> oss read/discover and work-a -> personal-p ticket:file.
	hubCfg := model.PolicyConfig{
		FilingRules: []model.FilingRule{
			{From: "work-a", To: "personal-p", Effect: "allow", Reason: "allow filing only"},
		},
		Rules: []model.PolicyRule{
			{
				ID:         "work-reads-oss",
				Principals: []string{"boundary:work"},
				Actions:    []string{ActionProjectDiscover, ActionDocRead, ActionRoadmapRead, ActionTicketRead},
				Boundaries: []string{model.BoundaryOSS},
				Effect:     "allow",
				Reason:     "work projects may read public/peers OSS items",
			},
		},
	}

	eng := NewEngine(hubCfg, projects)

	// 1. Same-compartment read/discover allowed for peers/public items.
	for _, act := range []string{ActionProjectDiscover, ActionDocRead, ActionRoadmapRead, ActionTicketRead} {
		dec := eng.Evaluate(ctx, Request{
			Principal: workA,
			Action:    act,
			Resource:  Resource{Project: "work-b", Visibility: model.VisibilityPeers},
		})
		if !dec.Allowed || dec.Effect != EffectAllow {
			t.Fatalf("same-compartment %s should be allowed, got %+v", act, dec)
		}
	}

	// 2. Cross-compartment read/discover denied by default (work -> personal, oss -> work).
	for _, tc := range []struct {
		p      Principal
		target string
	}{
		{workA, "personal-p"},
		{ossProj, "work-a"},
	} {
		for _, act := range []string{ActionProjectDiscover, ActionDocRead, ActionRoadmapRead, ActionTicketRead} {
			dec := eng.Evaluate(ctx, Request{
				Principal: tc.p,
				Action:    act,
				Resource:  Resource{Project: tc.target, Visibility: model.VisibilityPublic},
			})
			if dec.Allowed || dec.Effect != EffectDeny {
				t.Fatalf("cross-compartment %s (%s -> %s) should be denied by default, got %+v", act, tc.p.ID, tc.target, dec)
			}
		}
	}

	// 3. Configured work -> oss allows reading public/peers items.
	for _, vis := range []string{model.VisibilityPublic, model.VisibilityPeers} {
		dec := eng.Evaluate(ctx, Request{
			Principal: workA,
			Action:    ActionDocRead,
			Resource:  Resource{Project: "oss-p", Visibility: vis},
		})
		if !dec.Allowed || dec.Effect != EffectAllow {
			t.Fatalf("configured work -> oss doc:read (%s) should be allowed, got %+v", vis, dec)
		}
	}

	// 4. send (ticket:file) never implies read or discover.
	fileDec := eng.Evaluate(ctx, Request{
		Principal: workA,
		Action:    ActionTicketFile,
		Resource:  Resource{Project: "personal-p"},
	})
	if !fileDec.Allowed {
		t.Fatalf("expected ticket:file work-a -> personal-p to be allowed, got %+v", fileDec)
	}
	for _, act := range []string{ActionTicketRead, ActionProjectDiscover, ActionDocRead, ActionRoadmapRead} {
		dec := eng.Evaluate(ctx, Request{
			Principal: workA,
			Action:    act,
			Resource:  Resource{Project: "personal-p", Visibility: model.VisibilityPublic},
		})
		if dec.Allowed || dec.Effect != EffectDeny {
			t.Fatalf("ticket:file grant must never imply %s, got %+v", act, dec)
		}
	}

	// 5. Hub human principal can read/discover across compartments on the single-operator hub.
	if dec := eng.Evaluate(ctx, Request{
		Principal: human,
		Action:    ActionDocRead,
		Resource:  Resource{Project: "work-a", Visibility: model.VisibilityPrivate},
	}); !dec.Allowed {
		t.Fatalf("human should read private doc on hub, got %+v", dec)
	}
	_ = workB
}

func TestVisibilityFailClosed(t *testing.T) {
	ctx := context.Background()
	workA := PrincipalFromToken(config.ResolvedToken{Name: "work-a", Projects: []string{"work-a"}}, "")
	projects := []model.Project{
		{Slug: "work-a", Boundary: model.BoundaryWork},
		{Slug: "work-b", Boundary: model.BoundaryWork},
		{Slug: "oss-p", Boundary: model.BoundaryOSS},
	}

	eng := NewEngine(model.PolicyConfig{
		Rules: []model.PolicyRule{
			{
				ID:           "work-reads-oss-tagged",
				Principals:   []string{"boundary:work"},
				Actions:      []string{ActionDocRead, ActionRoadmapRead, ActionProjectDiscover},
				Boundaries:   []string{model.BoundaryOSS},
				AudienceTags: []string{"oss", "agents"},
				Effect:       "allow",
			},
		},
	}, projects)

	// Omitted visibility ("") fails closed to private for cross-project callers, even in same compartment.
	for _, act := range []string{ActionProjectDiscover, ActionDocRead, ActionRoadmapRead, ActionTicketRead} {
		dec := eng.Evaluate(ctx, Request{
			Principal: workA,
			Action:    act,
			Resource:  Resource{Project: "work-b"},
		})
		if dec.Allowed || dec.Effect != EffectDeny {
			t.Fatalf("omitted visibility on cross-project %s must fail closed, got %+v", act, dec)
		}
	}

	// Explicit private also fails closed even when work -> oss rule matches.
	decOSSPriv := eng.Evaluate(ctx, Request{
		Principal: workA,
		Action:    ActionDocRead,
		Resource:  Resource{Project: "oss-p", Visibility: model.VisibilityPrivate, AudienceTags: []string{"oss"}},
	})
	if decOSSPriv.Allowed || decOSSPriv.Effect != EffectDeny {
		t.Fatalf("private visibility must fail closed even with compartment allow rule, got %+v", decOSSPriv)
	}

	// Audience tag mismatch fails closed when rule requires audience_tags.
	decWrongTag := eng.Evaluate(ctx, Request{
		Principal: workA,
		Action:    ActionDocRead,
		Resource:  Resource{Project: "oss-p", Visibility: model.VisibilityPublic, AudienceTags: []string{"internal-only"}},
	})
	if decWrongTag.Allowed || decWrongTag.Effect != EffectDeny {
		t.Fatalf("mismatched audience tag should deny, got %+v", decWrongTag)
	}

	// Both compartment + audience tag + visibility permit -> allow.
	decOK := eng.Evaluate(ctx, Request{
		Principal: workA,
		Action:    ActionDocRead,
		Resource:  Resource{Project: "oss-p", Visibility: model.VisibilityPublic, AudienceTags: []string{"agents"}},
	})
	if !decOK.Allowed || decOK.Effect != EffectAllow {
		t.Fatalf("matching compartment, visibility, and audience should allow, got %+v", decOK)
	}

	// Owning project can read its own omitted/private items.
	decSelf := eng.Evaluate(ctx, Request{
		Principal: workA,
		Action:    ActionDocRead,
		Resource:  Resource{Project: "work-a"},
	})
	if !decSelf.Allowed || decSelf.Effect != EffectAllow {
		t.Fatalf("owning project should read its own private doc, got %+v", decSelf)
	}
}

func TestPropertyCompartmentAndVisibilityFailClosed(t *testing.T) {
	ctx := context.Background()
	projects := []model.Project{
		{Slug: "alpha", Boundary: model.BoundaryWork},
		{Slug: "beta", Boundary: model.BoundaryPersonal},
		{Slug: "gamma", Boundary: model.BoundaryFamily},
	}
	eng := NewEngine(model.PolicyConfig{
		FilingRules: []model.FilingRule{
			{From: "*", To: "*", Effect: "allow"},
		},
	}, projects)

	principals := []Principal{
		AnonymousPrincipal(),
		PrincipalFromToken(config.ResolvedToken{Name: "a", Projects: []string{"alpha"}}, ""),
		PrincipalFromToken(config.ResolvedToken{Name: "j", Projects: []string{"alpha"}, Jail: "j1"}, ""),
	}
	readActions := []string{ActionTicketRead, ActionProjectDiscover, ActionDocRead, ActionRoadmapRead}
	visibilities := []string{"", model.VisibilityPrivate, model.VisibilityPeers, model.VisibilityPublic, "bogus"}

	for _, p := range principals {
		for _, act := range readActions {
			for _, target := range []string{"beta", "gamma"} {
				for _, vis := range visibilities {
					dec := eng.Evaluate(ctx, Request{
						Principal: p,
						Action:    act,
						Resource:  Resource{Project: target, Visibility: vis},
					})
					if dec.Allowed || dec.Effect != EffectDeny {
						t.Fatalf("cross-compartment %s by %s on %s (vis=%q) must deny, got %+v", act, p.ID, target, vis, dec)
					}
				}
			}
		}
	}
}

func FuzzCompartmentVisibilityPolicy(f *testing.F) {
	f.Add(uint8(0), "doc:read", "alpha", "beta", "", "personal", "oss", "")
	f.Add(uint8(1), "roadmap:read", "alpha", "alpha", "private", "work", "work", "agents")
	f.Add(uint8(2), "project:discover", "alpha", "beta", "public", "work", "oss", "oss")
	f.Add(uint8(3), "ticket:read", "alpha", "beta", "peers", "family", "family", "")
	f.Add(uint8(4), "ticket:file", "alpha", "beta", "", "work", "personal", "")

	f.Fuzz(func(t *testing.T, pKind uint8, action, srcProj, dstProj, vis, srcBound, dstBound, tag string) {
		var p Principal
		switch pKind % 4 {
		case 0:
			p = PrincipalFromToken(config.ResolvedToken{Name: "proj", Projects: []string{srcProj}}, "")
		case 1:
			p = PrincipalFromToken(config.ResolvedToken{Name: "jail", Projects: []string{srcProj}, Jail: "lane"}, "")
		case 2:
			p = HumanPrincipal()
		default:
			p = AnonymousPrincipal()
		}

		eng := NewEngine(model.PolicyConfig{}, []model.Project{
			{Slug: srcProj, Boundary: srcBound},
			{Slug: dstProj, Boundary: dstBound},
		})
		req := Request{
			Principal: p,
			Action:    action,
			Resource: Resource{
				Project:        dstProj,
				TargetBoundary: dstBound,
				Visibility:     vis,
				AudienceTags:   []string{tag},
			},
		}
		d1 := eng.Evaluate(context.Background(), req)
		d2 := eng.Evaluate(context.Background(), req)
		if !reflect.DeepEqual(d1, d2) {
			t.Fatalf("non-deterministic decision: %+v vs %+v", d1, d2)
		}
		if p.Kind == PrincipalAnonymous && d1.Allowed {
			t.Fatalf("anonymous allowed: %+v", d1)
		}
		normAct := NormalizeAction(action)
		if (p.Kind == PrincipalProject || p.Kind == PrincipalJail) &&
			(normAct == ActionTicketRead || normAct == ActionProjectDiscover || normAct == ActionDocRead || normAct == ActionRoadmapRead) {
			normVis := model.NormalizeVisibility(vis)
			normDst := strings.ToLower(strings.TrimSpace(req.Resource.Project))
			sameProj := len(p.Projects) > 0 && p.Projects[0] != "" && p.Projects[0] == normDst
			if !sameProj && normVis == model.VisibilityPrivate && d1.Allowed {
				t.Fatalf("cross-project private %s must fail closed, got %+v", normAct, d1)
			}
		}
	})
}

func TestPRMutationDefaultHumanGateAndInternalCommentPreset(t *testing.T) {
	ctx := context.Background()
	agent := PrincipalFromToken(config.ResolvedToken{Name: "agent", Projects: []string{"alpha"}}, "")
	human := HumanPrincipal()

	// Default engine: no AutoPostNonApprovingCommentsOrgs configured.
	engDefault := NewEngine(model.PolicyConfig{}, []model.Project{
		{Slug: "alpha"},
	})

	prActions := []string{
		ActionGateReply,
		ActionGatePRReview,
		ActionGatePRMerge,
		ActionGatePRClose,
		ActionGatePRApproveCI,
		ActionGatePRCreate,
	}
	for _, act := range prActions {
		res := Resource{
			Project:       "alpha",
			Kind:          "pr",
			Provenance:    "github:acme/repo#12",
			GitHubRepo:    "acme/repo",
			PRReviewEvent: "COMMENT",
		}
		dAgent := engDefault.Evaluate(ctx, Request{Principal: agent, Action: act, Resource: res})
		if dAgent.Effect != EffectRequireHuman || dAgent.Allowed {
			t.Fatalf("default %s for agent = (%s, allowed=%v), want (require_human, false)", act, dAgent.Effect, dAgent.Allowed)
		}
		dHuman := engDefault.Evaluate(ctx, Request{Principal: human, Action: act, Resource: res})
		if dHuman.Effect != EffectRequireHuman || !dHuman.Allowed {
			t.Fatalf("default %s for human = (%s, allowed=%v), want (require_human, true)", act, dHuman.Effect, dHuman.Allowed)
		}
	}

	// Opt-in preset: AutoPostNonApprovingCommentsOrgs allows non-approving comments on configured orgs.
	engPreset := NewEngine(model.PolicyConfig{
		AutoPostNonApprovingCommentsOrgs: []string{"my-internal-org"},
	}, []model.Project{
		{Slug: "alpha"},
		{
			Slug: "beta",
			Policy: &model.PolicyConfig{
				AutoPostNonApprovingCommentsOrgs: []string{"beta-org"},
			},
		},
	})

	internalRes := Resource{
		Project:    "alpha",
		Kind:       "pr",
		Provenance: "github:my-internal-org/service#42",
		GitHubRepo: "my-internal-org/service",
	}

	// 1. Reply on internal org PR -> allow.
	if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGateReply, Resource: internalRes}); d.Effect != EffectAllow || !d.Allowed {
		t.Fatalf("internal org reply = (%s, allowed=%v), want (allow, true)", d.Effect, d.Allowed)
	}

	// 2. Non-approving reviews (COMMENT, REQUEST_CHANGES) on internal org PR -> allow.
	for _, ev := range []string{"COMMENT", "REQUEST_CHANGES"} {
		r := internalRes
		r.PRReviewEvent = ev
		if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGatePRReview, Resource: r}); d.Effect != EffectAllow || !d.Allowed {
			t.Fatalf("internal org review %s = (%s, allowed=%v), want (allow, true)", ev, d.Effect, d.Allowed)
		}
	}

	// 3. Approving review (APPROVE) on internal org PR -> still require_human!
	approveRes := internalRes
	approveRes.PRReviewEvent = "APPROVE"
	if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGatePRReview, Resource: approveRes}); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("internal org APPROVE = (%s, allowed=%v), want (require_human, false)", d.Effect, d.Allowed)
	}

	// 4. Merge, Close, ApproveCI, CreatePR on internal org PR -> still require_human!
	for _, act := range []string{ActionGatePRMerge, ActionGatePRClose, ActionGatePRApproveCI, ActionGatePRCreate} {
		if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: act, Resource: internalRes}); d.Effect != EffectRequireHuman || d.Allowed {
			t.Fatalf("internal org %s = (%s, allowed=%v), want (require_human, false)", act, d.Effect, d.Allowed)
		}
	}

	// 5. External org PR -> still require_human even for COMMENT/reply!
	extRes := Resource{
		Project:       "alpha",
		Kind:          "pr",
		Provenance:    "github:external-org/lib#9",
		GitHubRepo:    "external-org/lib",
		PRReviewEvent: "COMMENT",
	}
	if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGateReply, Resource: extRes}); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("external org reply = (%s, allowed=%v), want (require_human, false)", d.Effect, d.Allowed)
	}
	if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGatePRReview, Resource: extRes}); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("external org COMMENT review = (%s, allowed=%v), want (require_human, false)", d.Effect, d.Allowed)
	}

	// 6. Project-level AutoPostNonApprovingCommentsOrgs on beta.
	betaRes := Resource{
		Project:       "beta",
		Kind:          "pr",
		GitHubRepo:    "beta-org/app",
		PRReviewEvent: "COMMENT",
	}
	if d := engPreset.Evaluate(ctx, Request{Principal: agent, Action: ActionGatePRReview, Resource: betaRes}); d.Effect != EffectAllow || !d.Allowed {
		t.Fatalf("project-level org COMMENT review = (%s, allowed=%v), want (allow, true)", d.Effect, d.Allowed)
	}
}

func TestTrustedAuthorsWildcardAndDefaultGate1(t *testing.T) {
	ctx := context.Background()
	poller := PrincipalFromToken(config.ResolvedToken{Name: "github", Kind: "poller"}, "")

	// 1. Gate 1 holds when consider: hold is set and trusted_authors is unset, empty, or blank.
	for _, tc := range []struct {
		name    string
		trusted []string
	}{
		{name: "unset", trusted: nil},
		{name: "empty", trusted: []string{}},
		{name: "blank", trusted: []string{"  "}},
	} {
		eng := NewEngine(model.PolicyConfig{TrustedAuthors: tc.trusted, ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}}, nil)
		for _, author := range []string{"stranger", "dependabot[bot]", ""} {
			dec := eng.Evaluate(ctx, Request{
				Principal: poller,
				Action:    ActionGateAdmit,
				Resource:  Resource{Project: "alpha", Provenance: "github:o/r#1", Trust: "untrusted", GitHubAuthor: author},
			})
			if dec.Effect != EffectRequireHuman || dec.Allowed {
				t.Fatalf("%s trusted_authors with author %q: got (%s, allowed=%v), want (require_human, false)", tc.name, author, dec.Effect, dec.Allowed)
			}
		}
	}

	// 2. Hub-level wildcard '*' opts out of Gate 1 quarantine globally.
	engWildcard := NewEngine(model.PolicyConfig{TrustedAuthors: []string{" * "}}, nil)
	for _, author := range []string{"stranger", "dependabot[bot]", ""} {
		dec := engWildcard.Evaluate(ctx, Request{
			Principal: poller,
			Action:    ActionGateAdmit,
			Resource:  Resource{Project: "alpha", Provenance: "github:o/r#1", Trust: "untrusted", GitHubAuthor: author},
		})
		if dec.Effect != EffectAllow || !dec.Allowed || dec.Origin != "config.yaml" {
			t.Fatalf("hub wildcard '*' with author %q: got %+v, want allow from config.yaml", author, dec)
		}
	}

	// 3. Project-level wildcard '*' opts out only for that project; other projects stay quarantined.
	engProjWildcard := NewEngine(model.PolicyConfig{}, []model.Project{
		{Slug: "open", Policy: &model.PolicyConfig{TrustedAuthors: []string{"*"}}},
		{Slug: "guarded", Policy: nil, ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}},
	})
	if dec := engProjWildcard.Evaluate(ctx, Request{
		Principal: poller,
		Action:    ActionGateAdmit,
		Resource:  Resource{Project: "open", Provenance: "github:o/r#1", Trust: "untrusted", GitHubAuthor: "stranger"},
	}); dec.Effect != EffectAllow || !dec.Allowed || dec.Origin != "project.yaml:open" {
		t.Fatalf("project wildcard '*' on open: got %+v, want allow from project.yaml:open", dec)
	}
	if dec := engProjWildcard.Evaluate(ctx, Request{
		Principal: poller,
		Action:    ActionGateAdmit,
		Resource:  Resource{Project: "guarded", Provenance: "github:o/r#1", Trust: "untrusted", GitHubAuthor: "stranger"},
	}); dec.Effect != EffectRequireHuman || dec.Allowed {
		t.Fatalf("guarded project without wildcard: got (%s, allowed=%v), want (require_human, false)", dec.Effect, dec.Allowed)
	}
}

func TestBridgeTokenDerivesNonHumanBridgePrincipal(t *testing.T) {
	p := PrincipalFromToken(config.ResolvedToken{Name: "family", Kind: "bridge", Projects: []string{"Demo"}}, "")
	if p.Kind != PrincipalBridge || p.ID != "bridge:family" || p.IsHuman {
		t.Fatalf("bridge principal = %+v, want PrincipalBridge bridge:family IsHuman=false", p)
	}
	if !reflect.DeepEqual(p.Projects, []string{"demo"}) {
		t.Fatalf("bridge projects = %v, want [demo]", p.Projects)
	}
}

func TestBridgeSyncPolicy(t *testing.T) {
	ctx := context.Background()
	projects := []model.Project{{Slug: "demo"}, {Slug: "other"}}
	bridge := PrincipalFromToken(config.ResolvedToken{Name: "family", Kind: "bridge", Projects: []string{"demo"}}, "")
	unbound := PrincipalFromToken(config.ResolvedToken{Name: "family", Kind: "bridge"}, "")
	project := PrincipalFromToken(config.ResolvedToken{Name: "demo", Projects: []string{"demo"}}, "")
	consumer := ConsumerHumanPrincipal("hayley", []string{"demo"})
	human := HumanPrincipal()
	req := func(p Principal, proj string) Request {
		return Request{Principal: p, Action: ActionBridgeSync, Resource: Resource{Project: proj}}
	}

	eng := NewEngine(model.PolicyConfig{}, projects)
	if dec := eng.Evaluate(ctx, req(bridge, "demo")); !dec.Allowed {
		t.Fatalf("bridge bound to demo should sync demo: %+v", dec)
	}
	if dec := eng.Evaluate(ctx, req(bridge, "other")); dec.Allowed {
		t.Fatalf("bridge bound to demo must not sync other: %+v", dec)
	}
	if dec := eng.Evaluate(ctx, req(unbound, "demo")); dec.Allowed {
		t.Fatalf("unbound bridge must not sync: %+v", dec)
	}
	if dec := eng.Evaluate(ctx, req(human, "demo")); !dec.Allowed {
		t.Fatalf("hub-level human should sync: %+v", dec)
	}
	for label, p := range map[string]Principal{"project token": project, "consumer": consumer} {
		if dec := eng.Evaluate(ctx, req(p, "demo")); dec.Allowed {
			t.Fatalf("%s must not sync bridge: %+v", label, dec)
		}
	}

	// Precedence: an explicit forbid beats the bound-owner allow; require_human
	// beats allow; neither is satisfied by a bridge principal on its own.
	forbid := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		ID: "no-bridge", Principals: []string{"bridge:family"}, Actions: []string{ActionBridgeSync}, Effect: "deny",
	}}}, projects)
	if dec := forbid.Evaluate(ctx, req(bridge, "demo")); dec.Allowed {
		t.Fatalf("explicit deny must beat bound allow: %+v", dec)
	}
	gated := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		ID: "bridge-human", Principals: []string{"bridge:family"}, Actions: []string{ActionBridgeSync}, Effect: "require_human",
	}}}, projects)
	if dec := gated.Evaluate(ctx, req(bridge, "demo")); dec.Allowed {
		t.Fatalf("require_human must not be satisfied by a bridge principal: %+v", dec)
	}
	if dec := gated.Evaluate(ctx, req(human, "demo")); !dec.Allowed {
		t.Fatalf("require_human must be satisfied by host admin: %+v", dec)
	}
}

func TestRequestMaintainGrantedOnlyByQualifyingPair(t *testing.T) {
	ctx := context.Background()
	projects := []model.Project{{Slug: "alpha"}, {Slug: "beta"}}
	pair := func(id string, role, project string) Principal {
		return Principal{ID: id, Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: project, Role: role}}}
	}
	reporter := pair("participant:req", "reporter", "alpha")
	maintainer := pair("participant:mnt", "maintainer", "alpha")
	viewer := pair("participant:view", "viewer", "alpha")
	otherProj := pair("participant:other", "reporter", "beta")
	human := HumanPrincipal()
	req := func(p Principal, requester string) Request {
		return Request{Principal: p, Action: ActionRequestMaintain, Resource: Resource{Project: "alpha", Requester: requester}}
	}
	allowAll := []model.PolicyRule{
		{ID: "allow-rm", Principals: []string{"*"}, Actions: []string{ActionRequestMaintain}, Effect: "allow"},
		{ID: "allow-tu", Principals: []string{"*"}, Actions: []string{ActionTicketUpdate}, Effect: "allow"},
		{ID: "allow-star", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "allow"},
	}
	eng := NewEngine(model.PolicyConfig{Rules: allowAll}, projects)

	if dec := eng.Evaluate(ctx, req(reporter, reporter.ID)); !dec.Allowed {
		t.Fatalf("reporter requester should be allowed: %+v", dec)
	}
	if dec := eng.Evaluate(ctx, req(maintainer, maintainer.ID)); !dec.Allowed {
		t.Fatalf("maintainer requester should be allowed: %+v", dec)
	}
	refused := map[string]Request{
		"empty requester":     req(reporter, ""),
		"different requester": req(reporter, "participant:someone"),
		"padded requester":    req(reporter, " "+reporter.ID+" "),
		"viewer pair":         req(viewer, viewer.ID),
		"pair on other proj":  req(otherProj, otherProj.ID),
		"no pair":             req(AnonymousPrincipal(), ""),
	}
	for label, r := range refused {
		if dec := eng.Evaluate(ctx, r); dec.Allowed {
			t.Fatalf("%s must be refused, got %+v", label, dec)
		}
	}
	if dec := eng.Evaluate(ctx, req(human, "")); dec.Allowed {
		t.Fatalf("hub human without pair must be refused by allow rules: %+v", dec)
	}

	// require_human matching a human principal must not grant without a pair.
	gated := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "human-rm", Principals: []string{"*"}, Actions: []string{ActionRequestMaintain}, Effect: "require_human"},
	}}, projects)
	if dec := gated.Evaluate(ctx, req(human, human.ID)); dec.Allowed {
		t.Fatalf("require_human must not grant request:maintain: %+v", dec)
	}

	// A require_human rule naming request:maintain directly: an eligible non-human is refused, an eligible human is allowed.
	directRH := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "human-rm-direct", Principals: []string{"*"}, Actions: []string{ActionRequestMaintain}, Effect: "require_human"},
		{ID: "allow-star", Principals: []string{"*"}, Actions: []string{"*"}, Effect: "allow"},
	}}, projects)
	if dec := directRH.Evaluate(ctx, req(reporter, reporter.ID)); dec.Allowed {
		t.Fatalf("eligible non-human must be refused by require_human on request:maintain: %+v", dec)
	}
	if dec := directRH.Evaluate(ctx, req(maintainer, maintainer.ID)); dec.Allowed {
		t.Fatalf("eligible non-human maintainer must be refused by require_human on request:maintain: %+v", dec)
	}
	humanReporter := Principal{ID: "human:cookie", Kind: PrincipalHuman, IsHuman: true, Bindings: []model.ProjectBinding{{Project: "alpha", Role: "reporter"}}}
	if dec := directRH.Evaluate(ctx, Request{Principal: humanReporter, Action: ActionRequestMaintain, Resource: Resource{Project: "alpha", Requester: "human:cookie"}}); !dec.Allowed {
		t.Fatalf("eligible human must be allowed by require_human on request:maintain: %+v", dec)
	}

	// deny and require_human naming ticket:update constrain request:maintain; allow does not carry over.
	denyTU := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "deny-tu", Principals: []string{"*"}, Actions: []string{ActionTicketUpdate}, Effect: "deny"},
	}}, projects)
	if dec := denyTU.Evaluate(ctx, req(reporter, reporter.ID)); dec.Allowed {
		t.Fatalf("deny on ticket:update must refuse request:maintain: %+v", dec)
	}
	humanTU := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "human-tu", Principals: []string{"*"}, Actions: []string{ActionTicketUpdate}, Effect: "require_human"},
	}}, projects)
	if dec := humanTU.Evaluate(ctx, req(reporter, reporter.ID)); dec.Allowed {
		t.Fatalf("require_human on ticket:update must refuse non-human request:maintain: %+v", dec)
	}
	if dec := humanTU.Evaluate(ctx, Request{Principal: Principal{ID: "human:cookie", Kind: PrincipalHuman, IsHuman: true, Bindings: []model.ProjectBinding{{Project: "alpha", Role: "reporter"}}}, Action: ActionRequestMaintain, Resource: Resource{Project: "alpha", Requester: "human:cookie"}}); !dec.Allowed {
		t.Fatalf("eligible human should pass require_human on ticket:update: %+v", dec)
	}
	allowTU := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{
		{ID: "allow-tu", Principals: []string{"*"}, Actions: []string{ActionTicketUpdate}, Effect: "allow"},
	}}, projects)
	if dec := allowTU.Evaluate(ctx, req(AnonymousPrincipal(), "")); dec.Allowed {
		t.Fatalf("allow on ticket:update must not grant request:maintain: %+v", dec)
	}
	if dec := allowTU.Evaluate(ctx, req(viewer, viewer.ID)); dec.Allowed {
		t.Fatalf("allow on ticket:update must not grant request:maintain to viewer: %+v", dec)
	}

	// Eligible request refused by a matching deny naming request:maintain.
	denyRM := NewEngine(model.PolicyConfig{Rules: append([]model.PolicyRule{
		{ID: "deny-rm", Principals: []string{"*"}, Actions: []string{ActionRequestMaintain}, Effect: "deny"},
	}, allowAll...)}, projects)
	if dec := denyRM.Evaluate(ctx, req(reporter, reporter.ID)); dec.Allowed {
		t.Fatalf("deny must refuse eligible request: %+v", dec)
	}

	// Alias normalizes.
	if NormalizeAction("maintain_request") != ActionRequestMaintain {
		t.Fatalf("maintain_request must normalize to %s", ActionRequestMaintain)
	}

	// ticket:update decisions unchanged: a reporter still cannot update.
	bare := NewEngine(model.PolicyConfig{}, projects)
	if dec := bare.Evaluate(ctx, Request{Principal: reporter, Action: ActionTicketUpdate, Resource: Resource{Project: "alpha"}}); dec.Allowed {
		t.Fatalf("reporter must still not ticket:update: %+v", dec)
	}
}

func TestIsOwnerPrincipal(t *testing.T) {
	const slug = "alpha"
	cases := []struct {
		name string
		p    Principal
		want bool
	}{
		{"admin human", HumanPrincipal(), true},
		{"unscoped hub token", Principal{ID: "hub", Kind: PrincipalHub}, true},
		{"unscoped poller", Principal{ID: "poller", Kind: PrincipalPoller}, true},
		{"scope equals project", Principal{ID: "project:alpha", Kind: PrincipalProject, ScopeProject: slug, Projects: []string{slug}}, true},
		{"maintainer binding unscoped", Principal{ID: "participant:m", Kind: PrincipalParticipant,
			Bindings: []model.ProjectBinding{{Project: slug, Role: model.RoleMaintainer}}}, true},
		{"maintainer binding matching scope", Principal{ID: "participant:m", Kind: PrincipalParticipant, ScopeProject: slug,
			Bindings: []model.ProjectBinding{{Project: slug, Role: model.RoleMaintainer}}}, true},
		{"scope other project with this project listed", Principal{ID: "project:beta", Kind: PrincipalProject,
			ScopeProject: "beta", Projects: []string{"beta", slug}}, false},
		{"reporter binding", Principal{ID: "participant:r", Kind: PrincipalParticipant,
			Bindings: []model.ProjectBinding{{Project: slug, Role: model.RoleReporter}}}, false},
		{"consumer human", ConsumerHumanPrincipal("c", nil), false},
		{"anonymous", AnonymousPrincipal(), false},
	}
	for _, c := range cases {
		if got := IsOwnerPrincipal(c.p, slug); got != c.want {
			t.Errorf("%s: IsOwnerPrincipal = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPrincipalMatchesSelectorsAgreesWithEvaluate(t *testing.T) {
	hub := []model.Project{{Slug: "alpha", Boundary: model.BoundaryPersonal}}
	principals := []Principal{
		{ID: "project:alpha", Kind: PrincipalProject, Projects: []string{"alpha"}},
		{ID: "participant:r", Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleReporter}}},
		{ID: "poller", Kind: PrincipalPoller},
	}
	selectors := []string{"*", "project:alpha", "alpha", "project:*", "poller", "boundary:personal",
		"binding:alpha:reporter", "role:reporter", "role:viewer", "consumer:*"}
	for _, p := range principals {
		for _, sel := range selectors {
			e := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
				ID: "r", Principals: []string{sel}, Actions: []string{ActionTicketRead}, Effect: "allow",
			}}}, hub)
			d := e.Evaluate(context.Background(), Request{Principal: p, Action: ActionTicketRead,
				Resource: Resource{Project: "alpha", Visibility: "public"}})
			want := false
			for _, m := range d.MatchedRules {
				if m.ID == "r" {
					want = true
				}
			}
			got := e.PrincipalMatchesSelectors(p, "alpha", []string{sel})
			if got != want {
				t.Errorf("principal %s selector %q: helper=%v evaluate=%v", p.ID, sel, got, want)
			}
		}
	}
	e := NewEngine(model.PolicyConfig{}, hub)
	if e.PrincipalMatchesSelectors(HumanPrincipal(), "alpha", nil) {
		t.Error("empty selectors must match nobody")
	}
}

func TestAudienceForbidCovered(t *testing.T) {
	forbid := func(actions []string, principals []string) model.PolicyRule {
		return model.PolicyRule{Effect: "forbid", Actions: actions, Principals: principals}
	}
	discoverRoadmapTicket := []string{"project:discover", "roadmap:read", "ticket:read"}
	hub := []model.Project{{Slug: "alpha"}}
	cases := []struct {
		name string
		cfg  model.PolicyConfig
		proj []model.Project
		sels []string
		want bool
	}{
		{"roadmap and ticket only", model.PolicyConfig{Rules: []model.PolicyRule{forbid([]string{"roadmap:read", "ticket:read"}, []string{"*"})}}, hub, []string{"*"}, false},
		{"discover added", model.PolicyConfig{Rules: []model.PolicyRule{forbid(discoverRoadmapTicket, []string{"*"})}}, hub, []string{"*"}, true},
		{"wildcard action", model.PolicyConfig{Rules: []model.PolicyRule{forbid([]string{"*"}, []string{"*"})}}, hub, []string{"*"}, true},
		{"narrowing projects list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Projects: []string{"beta"}}}}, hub, []string{"*"}, false},
		{"narrowing kinds list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Kinds: []string{"bug"}}}}, hub, []string{"*"}, false},
		{"missing selector", model.PolicyConfig{Rules: []model.PolicyRule{forbid(discoverRoadmapTicket, []string{"role:viewer"})}}, hub, []string{"*", "role:viewer"}, false},
		{"all selectors present", model.PolicyConfig{Rules: []model.PolicyRule{forbid(discoverRoadmapTicket, []string{" Role:Viewer ", "*"})}}, hub, []string{"role:viewer"}, true},
		{"project rule counts", model.PolicyConfig{}, []model.Project{{Slug: "alpha", Policy: &model.PolicyConfig{Rules: []model.PolicyRule{forbid(discoverRoadmapTicket, []string{"*"})}}}}, []string{"*"}, true},
		{"empty selectors", model.PolicyConfig{}, hub, nil, true},
		{"exact selector without wildcard", model.PolicyConfig{Rules: []model.PolicyRule{forbid(discoverRoadmapTicket, []string{"role:viewer"})}}, hub, []string{"role:viewer"}, true},
		{"narrowing boundaries list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Boundaries: []string{"personal"}}}}, hub, []string{"*"}, false},
		{"narrowing visibilities list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Visibilities: []string{"public"}}}}, hub, []string{"*"}, false},
		{"narrowing audience tags list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, AudienceTags: []string{"team"}}}}, hub, []string{"*"}, false},
		{"narrowing provenances list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Provenances: []string{"sync"}}}}, hub, []string{"*"}, false},
		{"narrowing trusts list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Trusts: []string{"high"}}}}, hub, []string{"*"}, false},
		{"narrowing authors list", model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "deny", Actions: discoverRoadmapTicket, Principals: []string{"*"}, Authors: []string{"alice"}}}}, hub, []string{"*"}, false},
	}
	for _, c := range cases {
		e := NewEngine(c.cfg, c.proj)
		if got := e.AudienceForbidCovered("alpha", c.sels); got != c.want {
			t.Errorf("%s: AudienceForbidCovered = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCharterReadLikeDocRead(t *testing.T) {
	if NormalizeAction("charter:read") != ActionCharterRead || NormalizeAction("read_charter") != ActionCharterRead {
		t.Fatal("charter read aliases not normalized")
	}
	hub := []model.Project{{Slug: "alpha", Boundary: model.BoundaryPersonal}}
	viewer := Principal{ID: "participant:v", Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}}
	e := NewEngine(model.PolicyConfig{}, hub)
	res := Resource{Project: "alpha", Visibility: "public"}
	if d := e.Evaluate(context.Background(), Request{Principal: viewer, Action: ActionCharterRead, Resource: res}); d.Effect != EffectAllow {
		t.Errorf("viewer charter:read = %+v, want allow", d)
	}
	anon := AnonymousPrincipal()
	for _, vis := range []string{"public", "private"} {
		r := Resource{Project: "alpha", Visibility: vis}
		dc := e.Evaluate(context.Background(), Request{Principal: anon, Action: ActionCharterRead, Resource: r})
		dd := e.Evaluate(context.Background(), Request{Principal: anon, Action: ActionDocRead, Resource: r})
		if dc.Effect != dd.Effect {
			t.Errorf("visibility %s: charter:read=%s doc:read=%s", vis, dc.Effect, dd.Effect)
		}
	}
	f := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "forbid", Actions: []string{"charter:read"}, Principals: []string{"*"}}}}, hub)
	if d := f.Evaluate(context.Background(), Request{Principal: viewer, Action: ActionCharterRead, Resource: res}); d.Effect != EffectDeny {
		t.Errorf("forbid charter:read = %+v, want deny", d)
	}
}

func TestCharterReadIndependentOfDiscover(t *testing.T) {
	hub := []model.Project{{Slug: "alpha", Boundary: model.BoundaryPersonal}}
	viewer := Principal{ID: "participant:v", Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}}
	res := Resource{Project: "alpha", Visibility: "public"}
	priv := Resource{Project: "alpha", Visibility: "private"}
	ctx := context.Background()

	// An explicit project:discover forbid must not deny charter:read.
	forbidDiscover := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		Effect: "forbid", Actions: []string{ActionProjectDiscover}, Principals: []string{"*"}}}}, hub)
	if d := forbidDiscover.Evaluate(ctx, Request{Principal: viewer, Action: ActionCharterRead, Resource: res}); d.Effect != EffectAllow {
		t.Errorf("discover forbid denied charter:read: %+v", d)
	}
	if d := forbidDiscover.Evaluate(ctx, Request{Principal: viewer, Action: ActionProjectDiscover, Resource: res}); d.Effect != EffectDeny {
		t.Errorf("discover forbid did not deny project:discover: %+v", d)
	}

	// A charter:read allow grant must not change the project:discover decision.
	grantCharter := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		Effect: "allow", Actions: []string{ActionCharterRead}, Principals: []string{"*"}}}}, hub)
	baseline := NewEngine(model.PolicyConfig{}, hub)
	unbound := Principal{ID: "participant:u", Kind: PrincipalParticipant}
	for _, r := range []Resource{res, priv} {
		want := baseline.Evaluate(ctx, Request{Principal: unbound, Action: ActionProjectDiscover, Resource: r}).Effect
		got := grantCharter.Evaluate(ctx, Request{Principal: unbound, Action: ActionProjectDiscover, Resource: r}).Effect
		if got != want {
			t.Errorf("charter:read grant changed project:discover on %s: got %s, want %s", r.Visibility, got, want)
		}
	}
}

func TestTicketSubscribeGrantedToReporterAndMaintainerOnly(t *testing.T) {
	ctx := context.Background()
	hub := []model.Project{{Slug: "alpha"}, {Slug: "beta"}}
	e := NewEngine(model.PolicyConfig{}, hub)
	pair := func(role, project string) Principal {
		return Principal{ID: "participant:sub", Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: project, Role: role}}}
	}
	res := Resource{Project: "alpha"}
	cases := []struct {
		name string
		p    Principal
		want bool
	}{
		{"reporter on subscriber project", pair(model.RoleReporter, "alpha"), true},
		{"maintainer on subscriber project", pair(model.RoleMaintainer, "alpha"), true},
		{"viewer denied", pair(model.RoleViewer, "alpha"), false},
		{"reporter on other project denied", pair(model.RoleReporter, "beta"), false},
	}
	for _, c := range cases {
		dec := e.Evaluate(ctx, Request{Principal: c.p, Action: ActionTicketSubscribe, Resource: res})
		if dec.Allowed != c.want {
			t.Errorf("%s: allowed=%v, want %v (%+v)", c.name, dec.Allowed, c.want, dec)
		}
	}
	if NormalizeAction("lifecycle:subscribe") != ActionTicketSubscribe || NormalizeAction("subscribe") != ActionTicketSubscribe {
		t.Error("subscribe aliases must normalize")
	}
}

func TestTicketSubscribePrecedenceAndDefaults(t *testing.T) {
	ctx := context.Background()
	hub := []model.Project{{Slug: "alpha"}, {Slug: "beta"}}
	reporter := Principal{ID: "participant:sub", Kind: PrincipalParticipant, Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleReporter}}}
	human := Principal{ID: "human:cookie", Kind: PrincipalHuman, IsHuman: true, Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleReporter}}}
	req := func(p Principal) Request {
		return Request{Principal: p, Action: ActionTicketSubscribe, Resource: Resource{Project: "alpha"}}
	}
	deny := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		ID: "no-sub", Principals: []string{"participant:sub"}, Actions: []string{ActionTicketSubscribe}, Effect: "deny",
	}}}, hub)
	if dec := deny.Evaluate(ctx, req(reporter)); dec.Allowed {
		t.Fatalf("explicit deny must beat reporter grant: %+v", dec)
	}
	gated := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		ID: "sub-human", Principals: []string{"participant:sub"}, Actions: []string{ActionTicketSubscribe}, Effect: "require_human",
	}}}, hub)
	if dec := gated.Evaluate(ctx, req(reporter)); dec.Allowed {
		t.Fatalf("require_human must not be satisfied by a participant: %+v", dec)
	}
	plain := NewEngine(model.PolicyConfig{}, hub)
	if dec := plain.Evaluate(ctx, req(reporter)); !dec.Allowed {
		t.Fatalf("reporter on subscriber project must be allowed: %+v", dec)
	}
	if dec := plain.Evaluate(ctx, req(human)); !dec.Allowed {
		t.Fatalf("human reporter on subscriber project must be allowed: %+v", dec)
	}
	builtin := Principal{ID: "human:unbound", Kind: PrincipalHuman, IsHuman: true}
	if dec := plain.Evaluate(ctx, req(builtin)); !dec.Allowed {
		t.Fatalf("authenticated non-binding principal must get built-in allow: %+v", dec)
	}
	if NormalizeAction("ticket:subscribe") != ActionTicketSubscribe || NormalizeAction("lifecycle:subscribe") != ActionTicketSubscribe {
		t.Error("canonical and lifecycle aliases must normalize to ticket:subscribe")
	}
}
