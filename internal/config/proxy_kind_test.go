package config

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestProxyKindValidation(t *testing.T) {
	t.Parallel()
	refused := []TokenEntry{
		{Name: "p", Value: "v", Kind: "proxy", Jail: "j"},
		{Name: "p", Value: "v", Kind: "proxy", Bindings: []model.ProjectBinding{{Project: "alpha"}}},
		{Name: "p", Value: "v", Kind: "proxy", AllowCrossProjectFile: true},
		{Name: "p", Value: "v", Kind: "proxy", Projects: []string{"Not Valid!"}},
	}
	for _, e := range refused {
		if err := (&Config{Tokens: []TokenEntry{e}}).ValidateTokens(); err == nil {
			t.Errorf("ValidateTokens(%+v) = nil, want error", e)
		}
	}
	// Any valid slug is a legal cap even when allow_projects does not list it (OQ-PX2=A).
	ok := &Config{AllowProjects: []string{"alpha"}, Tokens: []TokenEntry{{Name: "p", Value: "v", Kind: "proxy", Projects: []string{"beta"}}}}
	if err := ok.ValidateTokens(); err != nil {
		t.Errorf("proxy cap outside allow_projects: %v, want nil", err)
	}
	bare := &Config{Tokens: []TokenEntry{{Name: "p", Value: "v", Kind: "proxy"}}}
	if err := bare.ValidateTokens(); err != nil {
		t.Errorf("bare proxy token: %v, want nil", err)
	}
}
