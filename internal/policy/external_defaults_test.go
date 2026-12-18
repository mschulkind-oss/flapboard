package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func extReq(action, kind string, extra func(*Resource)) Request {
	res := Resource{Project: "alpha", Kind: kind, Provenance: "github:o/r#1", Trust: "untrusted", GitHubAuthor: "stranger"}
	if extra != nil {
		extra(&res)
	}
	return Request{Principal: PrincipalFromToken(config.ResolvedToken{Name: "github", Kind: "poller"}, ""), Action: action, Resource: res}
}

func TestExternalDefaultsBuiltInValues(t *testing.T) {
	ctx := context.Background()
	eng := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha"}})

	// consider: allow admits without a human, and grants no build or design authority.
	admit := eng.Evaluate(ctx, extReq(ActionGateAdmit, "feature", nil))
	if admit.Effect != EffectAllow || admit.Origin != "default" {
		t.Fatalf("default consider should allow, got %+v", admit)
	}

	// repair: verified needs a recorded verification; a bug without one stays in investigation.
	bug := eng.Evaluate(ctx, extReq(ActionGateBuild, "bug", nil))
	if bug.Allowed || bug.Effect != EffectDeny {
		t.Fatalf("unverified bug must not auto-build by default, got %+v", bug)
	}
	bugVerified := eng.Evaluate(ctx, extReq(ActionGateBuild, "bug", func(r *Resource) { r.DefectVerified = true }))
	if bugVerified.Effect != EffectAllow || !bugVerified.Allowed {
		t.Fatalf("verified bug should allow scoped repair, got %+v", bugVerified)
	}

	// Verification never permits a feature build or any design work by default.
	feat := eng.Evaluate(ctx, extReq(ActionGateBuild, "feature", func(r *Resource) { r.DefectVerified = true }))
	if feat.Allowed || feat.Effect != EffectRequireHuman {
		t.Fatalf("feature must require human judgment, got %+v", feat)
	}
	design := eng.Evaluate(ctx, extReq(ActionGateDesign, "bug", func(r *Resource) { r.DefectVerified = true }))
	if design.Allowed || design.Effect != EffectRequireHuman || design.Origin != "default" {
		t.Fatalf("design must ask a human by default, got %+v", design)
	}
}

func TestExternalDefaultsHubAndProjectOverrides(t *testing.T) {
	ctx := context.Background()
	hub := model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold, Repair: model.RepairLabel, Design: model.DesignAllow}}
	eng := NewEngine(hub, []model.Project{{Slug: "alpha"}})
	if d := eng.Evaluate(ctx, extReq(ActionGateAdmit, "bug", nil)); d.Effect != EffectRequireHuman || d.Origin != "config.yaml" {
		t.Fatalf("hub consider hold should hold, got %+v", d)
	}
	if d := eng.Evaluate(ctx, extReq(ActionGateBuild, "bug", nil)); !d.Allowed || d.Origin != "config.yaml" {
		t.Fatalf("hub repair label should allow the auto-build kind, got %+v", d)
	}
	if d := eng.Evaluate(ctx, extReq(ActionGateDesign, "feature", nil)); !d.Allowed || d.Origin != "config.yaml" {
		t.Fatalf("hub design allow should permit design, got %+v", d)
	}

	// The project sidecar overrides the hub value without code changes.
	projEng := NewEngine(hub, []model.Project{{Slug: "alpha", ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderAllow, Repair: model.RepairAsk, Design: model.DesignAsk}}})
	if d := projEng.Evaluate(ctx, extReq(ActionGateAdmit, "bug", nil)); !d.Allowed || d.Origin != "external-defaults.yaml:alpha" {
		t.Fatalf("project consider allow should override hub hold, got %+v", d)
	}
	if d := projEng.Evaluate(ctx, extReq(ActionGateBuild, "bug", nil)); d.Allowed || d.Effect != EffectRequireHuman {
		t.Fatalf("project repair ask should require a human, got %+v", d)
	}
}

func TestExternalDefaultsInvalidSettingFailsClosed(t *testing.T) {
	ctx := context.Background()
	misplaced := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha", Policy: &model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}}}})
	if d := misplaced.Evaluate(ctx, extReq(ActionGateAdmit, "bug", nil)); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("misplaced project.yaml key must fail closed, got %+v", d)
	}
	bad := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha", ExternalDefaults: &model.ExternalActionDefaults{Repair: "always"}}})
	if d := bad.Evaluate(ctx, extReq(ActionGateBuild, "bug", func(r *Resource) { r.DefectVerified = true })); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("unknown sidecar value must fail closed, got %+v", d)
	}
	malformed := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha", ExternalDefaultsErr: "parse external-defaults.yaml: bad"}})
	if d := malformed.Evaluate(ctx, extReq(ActionGateAdmit, "bug", nil)); d.Effect != EffectRequireHuman || d.Allowed {
		t.Fatalf("malformed sidecar must fail closed, got %+v", d)
	}
}

func TestPublicationActionsStayIndependentOfConsider(t *testing.T) {
	ctx := context.Background()
	allow := NewEngine(model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderAllow}}, []model.Project{{Slug: "alpha"}})
	hold := NewEngine(model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}}, []model.Project{{Slug: "alpha"}})
	a := allow.Evaluate(ctx, extReq(ActionGatePublish, "bug", nil))
	h := hold.Evaluate(ctx, extReq(ActionGatePublish, "bug", nil))
	if a.Effect != h.Effect || a.Allowed != h.Allowed {
		t.Fatalf("consider must not change publish: allow=%+v hold=%+v", a, h)
	}
}

func TestExternalDefaultsValidateAndTokenFlags(t *testing.T) {
	if err := config.ValidateExternalDefaults(&model.ExternalActionDefaults{Consider: "maybe"}); err == nil {
		t.Fatal("unknown consider value must be rejected at config load")
	}
	p := PrincipalFromToken(config.ResolvedToken{Name: "v", Kind: "poller", DefectVerifier: true, ExternalIdentities: []string{"github:bob"}}, "")
	if !p.DefectVerifier || len(p.ExternalIdentities) != 1 {
		t.Fatalf("token verifier fields not carried onto principal: %+v", p)
	}
}

// TestExternalDefaultsMalformedSettingFailsClosed checks that a bad consider or repair value
// yields an invalid-setting denial, even when a trusted author would otherwise admit or the kind
// is not auto-build.
func TestExternalDefaultsMalformedSettingFailsClosed(t *testing.T) {
	ctx := context.Background()
	trusted := model.PolicyConfig{TrustedAuthors: []string{"stranger"}, ExternalDefaults: &model.ExternalActionDefaults{Consider: "bogus"}}
	eng := NewEngine(trusted, []model.Project{{Slug: "alpha"}})
	d := eng.Evaluate(ctx, extReq(ActionGateAdmit, "bug", nil))
	if d.Allowed || !hasRule(d, "invalid-setting:external_defaults.consider") {
		t.Fatalf("malformed consider must fail closed before trusted-author admit, got %+v", d)
	}
	badRepair := model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Repair: "bogus"}}
	eng = NewEngine(badRepair, []model.Project{{Slug: "alpha"}})
	d = eng.Evaluate(ctx, extReq(ActionGateBuild, "feature", nil))
	if d.Allowed || !hasRule(d, "invalid-setting:external_defaults.repair") {
		t.Fatalf("malformed repair must not fall through for a non-auto-build kind, got %+v", d)
	}
}

func hasRule(d Decision, id string) bool {
	for _, m := range d.MatchedRules {
		if m.ID == id {
			return true
		}
	}
	return false
}
