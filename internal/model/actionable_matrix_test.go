package model

import (
	"slices"
	"testing"
)

// TestActionableForExhaustiveRoleMatrix pins the actionable_for role of every status of every built-in
// board type, so a new or edited stage cannot silently change who gets woken.
func TestActionableForExhaustiveRoleMatrix(t *testing.T) {
	want := map[string]map[string][]string{
		BoardTypeManaged: {
			"open":        {RoleOwner},
			"triaged":     {},
			"in_progress": {},
			"needs_info":  {RoleFiler},
			"paused":      {},
			"resolved":    {RoleFiler},
			"closed":      {RoleFiler},
			"wontfix":     {RoleFiler},
		},
		BoardTypeExternal: {
			"open":       {},
			"upstreamed": {RoleFiler},
			"resolved":   {RoleFiler},
			"dismissed":  {RoleFiler},
		},
	}
	known := []string{RoleOwner, RoleFiler, RoleHuman}
	for boardType, statuses := range want {
		bt, ok := LookupBoardType(boardType)
		if !ok {
			t.Fatalf("LookupBoardType(%q) missing", boardType)
		}
		if len(bt.Statuses) != len(statuses) {
			t.Fatalf("%s: %d statuses, matrix covers %d", boardType, len(bt.Statuses), len(statuses))
		}
		for _, status := range bt.Statuses {
			exp, ok := statuses[status]
			if !ok {
				t.Fatalf("%s: status %q missing from role matrix", boardType, status)
			}
			got := ActionableFor(boardType, status)
			if got == nil || !slices.Equal(got, exp) {
				t.Fatalf("ActionableFor(%q, %q) = %v, want %v", boardType, status, got, exp)
			}
			for _, r := range got {
				if !slices.Contains(known, r) {
					t.Fatalf("ActionableFor(%q, %q) has unknown role %q", boardType, status, r)
				}
			}
		}
	}
}
