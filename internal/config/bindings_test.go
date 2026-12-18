package config

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestTokenBindingsValidation(t *testing.T) {
	b := func(p, r string) model.ProjectBinding { return model.ProjectBinding{Project: p, Role: r} }

	c := &Config{Tokens: []TokenEntry{{Name: "t", Value: "v", Bindings: []model.ProjectBinding{b("beta", "reporter"), b("alpha", "maintainer"), b("alpha", "maintainer")}}}}
	res, err := c.ResolveTokenScopes()
	if err != nil || len(res) != 1 {
		t.Fatalf("resolve: %v %+v", err, res)
	}
	if got := res[0].Bindings; len(got) != 2 || got[0].Key() != "alpha:maintainer" || got[1].Key() != "beta:reporter" {
		t.Fatalf("bindings not canonical: %+v", got)
	}
	if !slicesEq(res[0].Projects, []string{"alpha", "beta"}) {
		t.Fatalf("projects = %v", res[0].Projects)
	}

	bad := []*Config{
		{Tokens: []TokenEntry{{Value: "v", Bindings: []model.ProjectBinding{b("alpha", "viewer")}}}},           // no name
		{Tokens: []TokenEntry{{Name: "t", Value: "v", Bindings: []model.ProjectBinding{b("alpha", "admin")}}}}, // unknown role
		{Tokens: []TokenEntry{{Name: "t", Value: "v", Project: "gamma", Bindings: []model.ProjectBinding{b("alpha", "viewer")}}}},
	}
	for i, cfg := range bad {
		if _, err := cfg.ResolveTokenScopes(); err == nil {
			t.Fatalf("case %d: expected error", i)
		}
	}
}

func slicesEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
