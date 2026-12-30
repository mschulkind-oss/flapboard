package hub

import (
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// dutyProjectsForStatus snapshots the project-duty recipients of a status change to status: the owner for
// an owner role, the filing project for a filer role (plus existing watchers on terminal states), and every
// project whose per-ticket watcher rule names status (D-AL4). Human roles are not agent project delivery.
// Rule matches pass scope and visibility first (see ruleSubscriberEligible). The result is sorted and
// deduplicated.
func (h *Hub) dutyProjectsForStatus(btype string, t model.Ticket, status string) []string {
	var out []string
	add := func(raw string) {
		if p := model.CanonicalProject(raw); p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	roles := model.ActionableFor(btype, status)
	if slices.Contains(roles, model.RoleOwner) {
		// t.Project is a bare slug, not a "project:<slug>" actor, so it is normalized directly.
		if p := strings.ToLower(strings.TrimSpace(t.Project)); p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if slices.Contains(roles, model.RoleFiler) {
		add(t.Reporter)
		if model.IsTerminalStatusForType(btype, status) {
			for _, w := range t.Watchers {
				add(w)
			}
		}
	}
	for subscriber, rule := range ticketWatcherRules(t) {
		if p := model.CanonicalProject(subscriber); p != "" && rule.MatchesStatus(status) &&
			!slices.Contains(out, p) && h.ruleSubscriberEligible(t, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// dutyProjectsForMetadata snapshots the projects whose watcher rule subscribes to metadata-only updates,
// after the same scope and visibility filtering as status rules.
func (h *Hub) dutyProjectsForMetadata(t model.Ticket) []string {
	var out []string
	for subscriber, rule := range ticketWatcherRules(t) {
		if p := model.CanonicalProject(subscriber); p != "" && rule.MatchesMetadata() &&
			!slices.Contains(out, p) && h.ruleSubscriberEligible(t, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// ruleSubscriberEligible reports whether a watcher-rule subscriber project p may be snapshotted for t.
// Scope: p must be an adopted project. Visibility: a private ticket is snapshotted for a rule-only
// subscriber only when p already holds a relationship to it (owner, filer, or watcher); public, internal,
// and peers tickets pass. Per-principal ticket:read is still enforced on every delivered event by the
// server's read gate.
func (h *Hub) ruleSubscriberEligible(t model.Ticket, p string) bool {
	if _, err := h.store.GetProject(p); err != nil {
		return false
	}
	vis, _ := h.ResolveTicketVisibility(t)
	if model.NormalizeVisibility(vis) != model.VisibilityPrivate {
		return true
	}
	if p == t.Project || p == model.CanonicalProject(t.Reporter) {
		return true
	}
	for _, w := range t.Watchers {
		if model.CanonicalProject(w) == p {
			return true
		}
	}
	return false
}

// setStatusDutyProjects records the duty snapshot of a status change on payload. A draft has no audience.
func (h *Hub) setStatusDutyProjects(payload map[string]any, t model.Ticket, status string) {
	if t.Draft {
		payload[index.DutyProjectsKey] = []string{}
		return
	}
	btype := model.BoardTypeManaged
	if proj, err := h.store.GetProject(t.Project); err == nil {
		btype = proj.EffectiveType()
	}
	payload[index.DutyProjectsKey] = h.dutyProjectsForStatus(btype, t, status)
}
