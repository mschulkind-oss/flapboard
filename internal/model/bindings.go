package model

import (
	"fmt"
	"slices"
	"strings"
)

// Canonical roles for approved (project, role) bindings. Unknown roles fail closed.
const (
	RoleViewer     = "viewer"
	RoleReporter   = "reporter"
	RoleMaintainer = "maintainer"
)

// ProjectBinding is one approved (project, role) pair configured on a token entry.
type ProjectBinding struct {
	Project string `yaml:"project" json:"project"`
	Role    string `yaml:"role" json:"role"`
}

// Key returns the canonical "<project>:<role>" identifier for the binding.
func (b ProjectBinding) Key() string {
	return b.Project + ":" + b.Role
}

// NormalizeBindingRole lowercases and trims raw and reports whether it is a canonical role.
func NormalizeBindingRole(raw string) (string, bool) {
	r := strings.ToLower(strings.TrimSpace(raw))
	switch r {
	case RoleViewer, RoleReporter, RoleMaintainer:
		return r, true
	}
	return "", false
}

// NormalizeProjectBindings validates, deduplicates, and sorts bindings by (Project ASC, Role ASC).
func NormalizeProjectBindings(in []ProjectBinding) ([]ProjectBinding, error) {
	var out []ProjectBinding
	for _, b := range in {
		p := strings.ToLower(strings.TrimSpace(b.Project))
		if err := ValidateProjectSlug(p); err != nil {
			return nil, fmt.Errorf("binding project: %w", err)
		}
		r, ok := NormalizeBindingRole(b.Role)
		if !ok {
			return nil, fmt.Errorf("binding %q: unknown role %q (want viewer, reporter, or maintainer)", p, b.Role)
		}
		nb := ProjectBinding{Project: p, Role: r}
		if !slices.Contains(out, nb) {
			out = append(out, nb)
		}
	}
	slices.SortFunc(out, func(a, b ProjectBinding) int {
		if c := strings.Compare(a.Project, b.Project); c != 0 {
			return c
		}
		return strings.Compare(a.Role, b.Role)
	})
	return out, nil
}
