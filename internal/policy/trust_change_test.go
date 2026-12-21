package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func trustReq(p Principal, project string) Request {
	return Request{Principal: p, Action: ActionTrustChange, Resource: Resource{Project: project}}
}

func TestNormalizeTrustChangeAliases(t *testing.T) {
	for _, raw := range []string{"trust:change", "trust_change", "change_trust", " Trust_Change "} {
		if got := NormalizeAction(raw); got != ActionTrustChange {
			t.Fatalf("NormalizeAction(%q) = %q, want %q", raw, got, ActionTrustChange)
		}
	}
}

func TestTrustChangeEvaluateMatrix(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(model.PolicyConfig{}, nil)
	alphaMaint := model.ProjectBinding{Project: "alpha", Role: model.RoleMaintainer}
	alphaRep := model.ProjectBinding{Project: "alpha", Role: model.RoleReporter}

	changer := PrincipalFromToken(config.ResolvedToken{Name: "triage", TrustChanger: true}, "")
	plain := PrincipalFromToken(config.ResolvedToken{Name: "plain"}, "")
	boundMaint := PrincipalFromToken(config.ResolvedToken{Name: "pair", TrustChanger: true, Projects: []string{"alpha"}, Bindings: []model.ProjectBinding{alphaMaint}}, "")
	boundRep := PrincipalFromToken(config.ResolvedToken{Name: "pair", TrustChanger: true, Projects: []string{"alpha"}, Bindings: []model.ProjectBinding{alphaRep}}, "")
	poller := PrincipalFromToken(config.ResolvedToken{Name: "p", Kind: "poller", TrustChanger: true}, "")
	bridge := PrincipalFromToken(config.ResolvedToken{Name: "b", Kind: "bridge", TrustChanger: true}, "")
	consumer := ConsumerHumanPrincipal("browser", nil)
	consumer.TrustChanger = true

	cases := []struct {
		name    string
		p       Principal
		project string
		want    bool
		effect  Effect
	}{
		{"host human", HumanPrincipal(), "alpha", true, EffectRequireHuman},
		{"ordinary token", plain, "alpha", false, EffectRequireHuman},
		{"trust_changer token", changer, "alpha", true, EffectAllow},
		{"bound maintainer on project", boundMaint, "alpha", true, EffectAllow},
		{"bound maintainer off project", boundMaint, "beta", false, EffectRequireHuman},
		{"bound reporter only", boundRep, "alpha", false, EffectRequireHuman},
		{"poller denied", poller, "alpha", false, EffectDeny},
		{"bridge denied", bridge, "alpha", false, EffectDeny},
		{"consumer denied", consumer, "alpha", false, EffectDeny},
		{"anonymous denied", AnonymousPrincipal(), "alpha", false, EffectDeny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := eng.Evaluate(ctx, trustReq(tc.p, tc.project))
			if dec.Allowed != tc.want || dec.Effect != tc.effect {
				t.Fatalf("decision = allowed:%v effect:%s, want allowed:%v effect:%s (%+v)", dec.Allowed, dec.Effect, tc.want, tc.effect, dec)
			}
		})
	}
}

func TestTrustChangeExplicitRulesCannotBypassGate(t *testing.T) {
	ctx := context.Background()
	allowRule := model.PolicyRule{ID: "allow-trust", Principals: []string{"*"}, Actions: []string{ActionTrustChange}, Projects: []string{"alpha"}, Effect: "allow"}
	denyRule := model.PolicyRule{ID: "deny-trust", Principals: []string{"*"}, Actions: []string{ActionTrustChange}, Projects: []string{"alpha"}, Effect: "forbid"}
	humanRule := model.PolicyRule{ID: "human-trust", Principals: []string{"*"}, Actions: []string{ActionTrustChange}, Projects: []string{"alpha"}, Effect: "require_human"}
	plain := PrincipalFromToken(config.ResolvedToken{Name: "plain"}, "")
	changer := PrincipalFromToken(config.ResolvedToken{Name: "triage", TrustChanger: true}, "")

	allowEng := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{allowRule}}, nil)
	if dec := allowEng.Evaluate(ctx, trustReq(plain, "alpha")); dec.Allowed {
		t.Fatalf("explicit allow bypassed require_human for ordinary token: %+v", dec)
	}
	if dec := allowEng.Evaluate(ctx, trustReq(changer, "alpha")); !dec.Allowed {
		t.Fatalf("trust_changer token denied under explicit allow: %+v", dec)
	}

	denyEng := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{denyRule}}, nil)
	if dec := denyEng.Evaluate(ctx, trustReq(changer, "alpha")); dec.Allowed || dec.Effect != EffectDeny {
		t.Fatalf("explicit deny did not win over trust_changer: %+v", dec)
	}

	humanEng := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{humanRule}}, nil)
	if dec := humanEng.Evaluate(ctx, trustReq(changer, "alpha")); dec.Allowed {
		t.Fatalf("explicit require_human did not tighten trust_changer: %+v", dec)
	}
}

func TestTrustChangerPropagatesThroughProxyPrincipal(t *testing.T) {
	p := PrincipalFromProxy(config.ResolvedToken{Name: "proxy", Kind: "proxy", TrustChanger: true}, "alpha", "")
	if !p.TrustChanger {
		t.Fatalf("proxy principal lost trust_changer: %+v", p)
	}
	if dec := NewEngine(model.PolicyConfig{}, nil).Evaluate(context.Background(), trustReq(p, "alpha")); !dec.Allowed {
		t.Fatalf("proxy trust_changer denied: %+v", dec)
	}
}
