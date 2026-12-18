package model

import "testing"

func TestNormalizeBindingRoleFailsClosed(t *testing.T) {
	for _, raw := range []string{" Viewer ", "REPORTER", "maintainer"} {
		if r, ok := NormalizeBindingRole(raw); !ok || r == "" {
			t.Fatalf("role %q should normalize", raw)
		}
	}
	for _, raw := range []string{"", "admin", "owner", "maintainers"} {
		if _, ok := NormalizeBindingRole(raw); ok {
			t.Fatalf("role %q must be rejected", raw)
		}
	}
}

func TestNormalizeProjectBindingsCanonical(t *testing.T) {
	in := []ProjectBinding{
		{Project: " Beta ", Role: "Reporter"},
		{Project: "alpha", Role: "maintainer"},
		{Project: "alpha", Role: "MAINTAINER"},
	}
	out, err := NormalizeProjectBindings(in)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(out) != 2 || out[0].Key() != "alpha:maintainer" || out[1].Key() != "beta:reporter" {
		t.Fatalf("not canonical/sorted/deduped: %+v", out)
	}
}

func TestNormalizeProjectBindingsRejectsInvalid(t *testing.T) {
	bad := [][]ProjectBinding{
		{{Project: "alpha", Role: "admin"}},
		{{Project: "Bad Slug!", Role: "viewer"}},
		{{Project: "", Role: "viewer"}},
	}
	for i, in := range bad {
		if out, err := NormalizeProjectBindings(in); err == nil {
			t.Fatalf("case %d: expected error, got %+v", i, out)
		}
	}
}
