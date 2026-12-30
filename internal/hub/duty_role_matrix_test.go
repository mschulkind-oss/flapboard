package hub

import (
	"slices"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestDutyProjectsOwnerRoleWakesBareProject proves that an owner-role status (including a reopen back
// to open) wakes the ticket's bare owning project, and that informational statuses wake nobody.
func TestDutyProjectsOwnerRoleWakesBareProject(t *testing.T) {
	t.Parallel()
	h := &Hub{}
	tk := model.Ticket{ID: "TILLR-1", Project: "tillr", Reporter: "project:flapboard/agent"}
	if got := h.dutyProjectsForStatus(model.BoardTypeManaged, tk, "open"); !slices.Equal(got, []string{"tillr"}) {
		t.Fatalf("reopen (open) duty_projects = %v, want [tillr]", got)
	}
	if got := h.dutyProjectsForStatus(model.BoardTypeManaged, tk, "triaged"); len(got) != 0 {
		t.Fatalf("triaged duty_projects = %v, want none", got)
	}
}

// TestDutyProjectsRoleMatrixExhaustive walks every built-in board type and status and checks the duty
// recipients against the ActionableFor role matrix: owner -> project, filer -> reporter.
func TestDutyProjectsRoleMatrixExhaustive(t *testing.T) {
	t.Parallel()
	h := &Hub{}
	tk := model.Ticket{ID: "TILLR-2", Project: "tillr", Reporter: "project:flapboard/agent"}
	for _, bt := range []string{model.BoardTypeManaged, model.BoardTypeExternal} {
		proj, ok := model.LookupBoardType(bt)
		if !ok {
			t.Fatalf("LookupBoardType(%q) missing", bt)
		}
		for _, status := range proj.Statuses {
			roles := model.ActionableFor(bt, status)
			got := h.dutyProjectsForStatus(bt, tk, status)
			var want []string
			if slices.Contains(roles, model.RoleOwner) {
				want = append(want, "tillr")
			}
			if slices.Contains(roles, model.RoleFiler) {
				want = append(want, "flapboard")
			}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("%s/%s duty_projects = %v, want %v (roles %v)", bt, status, got, want, roles)
			}
		}
	}
}
