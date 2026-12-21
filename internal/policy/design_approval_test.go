package policy

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestDesignApprovedGrantsOnlyGateDesign(t *testing.T) {
	ctx := context.Background()
	approved := func(r *Resource) { r.DesignApproved = true }

	eng := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha"}})
	d := eng.Evaluate(ctx, extReq(ActionGateDesign, "feature", approved))
	if !d.Allowed || d.Effect != EffectAllow || d.MatchedRules[0].ID != "human-approved:design" {
		t.Fatalf("approved design should allow over design: ask default, got %+v", d)
	}
	if plain := eng.Evaluate(ctx, extReq(ActionGateDesign, "feature", nil)); plain.Allowed {
		t.Fatalf("unapproved design must still ask, got %+v", plain)
	}

	// Build, publish, and reply authority are never granted by design approval.
	for _, action := range []string{ActionGateBuild, ActionGatePublish, ActionGateReply, ActionGateCloseExternal} {
		if got := eng.Evaluate(ctx, extReq(action, "feature", approved)); got.Allowed && got.MatchedRules != nil && got.MatchedRules[0].ID == "human-approved:design" {
			t.Fatalf("%s must not be granted by design approval, got %+v", action, got)
		}
	}
	if build := eng.Evaluate(ctx, extReq(ActionGateBuild, "feature", approved)); build.Allowed {
		t.Fatalf("design approval must not grant gate:build, got %+v", build)
	}

	// Explicit deny still wins over design approval.
	denyEng := NewEngine(model.PolicyConfig{Rules: []model.PolicyRule{{
		Effect:     "deny",
		Actions:    []string{ActionGateDesign},
		Reason:     "no design",
		Principals: nil,
	}}}, []model.Project{{Slug: "alpha"}})
	if got := denyEng.Evaluate(ctx, extReq(ActionGateDesign, "feature", approved)); got.Allowed {
		t.Fatalf("explicit deny must win over design approval, got %+v", got)
	}

	// Malformed design setting still fails closed even when approved.
	badEng := NewEngine(model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Design: "bogus"}}, []model.Project{{Slug: "alpha"}})
	if got := badEng.Evaluate(ctx, extReq(ActionGateDesign, "feature", approved)); got.Allowed {
		t.Fatalf("malformed design setting must fail closed, got %+v", got)
	}
}
