package policy

import (
	"context"
	"slices"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// pipelinePrincipal runs the production path: config entries -> ValidateTokens ->
// ResolveTokenScopes -> the principal derivation for the token's kind. Each case is a
// config.TokenEntry, never a hand-built Principal literal.
func pipelinePrincipal(t *testing.T, entry config.TokenEntry, scope, caller string) (Principal, config.ResolvedToken) {
	t.Helper()
	cfg := &config.Config{Tokens: []config.TokenEntry{entry}}
	if err := cfg.ValidateTokens(); err != nil {
		t.Fatalf("ValidateTokens(%q): %v", entry.Name, err)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatalf("ResolveTokenScopes(%q): %v", entry.Name, err)
	}
	if len(resolved) != 1 {
		t.Fatalf("ResolveTokenScopes(%q) = %d tokens, want 1", entry.Name, len(resolved))
	}
	tok := resolved[0]
	if tok.Kind == config.TokenKindProxy {
		return PrincipalFromProxy(tok, caller, scope), tok
	}
	return PrincipalFromToken(tok, scope), tok
}

func TestPrincipalPipelineMatrix(t *testing.T) {
	maintainerAlpha := []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}}
	viewerAlpha := []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}
	cases := []struct {
		name         string
		entry        config.TokenEntry
		scope        string
		caller       string
		wantID       string
		wantKind     PrincipalKind
		wantScope    string
		wantProjects []string
		wantBinding  bool
		wantProxy    bool
	}{
		{name: "hub token", entry: config.TokenEntry{Name: "hub", Value: "v"}, wantID: "hub:hub", wantKind: PrincipalHub},
		{name: "hub token scoped by trusted header", entry: config.TokenEntry{Name: "hub", Value: "v"}, scope: "Alpha", wantID: "hub:hub", wantKind: PrincipalHub, wantScope: "alpha"},
		{name: "project token", entry: config.TokenEntry{Name: "agent", Value: "v", Project: "alpha"}, wantID: "project:alpha", wantKind: PrincipalProject, wantProjects: []string{"alpha"}},
		{name: "project token ignores out-of-bound scope", entry: config.TokenEntry{Name: "agent", Value: "v", Project: "alpha"}, scope: "beta", wantID: "project:alpha", wantKind: PrincipalProject, wantProjects: []string{"alpha"}},
		{name: "project token in-bound scope", entry: config.TokenEntry{Name: "agent", Value: "v", Projects: []string{"alpha", "beta"}}, scope: "beta", wantID: "project:beta", wantKind: PrincipalProject, wantScope: "beta", wantProjects: []string{"alpha", "beta"}},
		{name: "poller token", entry: config.TokenEntry{Name: "gh", Value: "v", Kind: "poller"}, wantID: "poller:gh", wantKind: PrincipalPoller},
		{name: "bridge token", entry: config.TokenEntry{Name: "br", Value: "v", Kind: "bridge", Projects: []string{"alpha"}}, wantID: "bridge:br", wantKind: PrincipalBridge, wantProjects: []string{"alpha"}},
		{name: "jail token", entry: config.TokenEntry{Name: "w", Value: "v", Jail: "lane-1", Projects: []string{"alpha"}}, wantID: "jail:lane-1", wantKind: PrincipalJail, wantProjects: []string{"alpha"}},
		{name: "maintainer binding", entry: config.TokenEntry{Name: "m", Value: "v", Bindings: maintainerAlpha}, wantID: "participant:m", wantKind: PrincipalParticipant, wantProjects: []string{"alpha"}, wantBinding: true},
		{name: "viewer binding", entry: config.TokenEntry{Name: "vw", Value: "v", Bindings: viewerAlpha}, wantID: "participant:vw", wantKind: PrincipalParticipant, wantProjects: []string{"alpha"}, wantBinding: true},
		{name: "binding narrowed to empty by scope stays binding-enforced", entry: config.TokenEntry{Name: "m", Value: "v", Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleMaintainer}}}, scope: "alpha", wantID: "participant:m", wantKind: PrincipalParticipant, wantProjects: []string{"beta"}, wantBinding: true},
		{name: "trust changer token", entry: config.TokenEntry{Name: "tc", Value: "v", Project: "alpha", TrustChanger: true}, wantID: "project:alpha", wantKind: PrincipalProject, wantProjects: []string{"alpha"}},
		{name: "proxy token asserts caller", entry: config.TokenEntry{Name: "yolo", Value: "v", Kind: "proxy"}, caller: "Alpha", wantID: "project:alpha", wantKind: PrincipalProject, wantProxy: true},
		{name: "proxy token confined by scope", entry: config.TokenEntry{Name: "yolo", Value: "v", Kind: "proxy"}, caller: "alpha", scope: "beta", wantID: "project:alpha", wantKind: PrincipalProject, wantScope: "beta", wantProjects: []string{"beta"}, wantProxy: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := pipelinePrincipal(t, tc.entry, tc.scope, tc.caller)
			if p.ID != tc.wantID || p.Kind != tc.wantKind {
				t.Fatalf("principal = %q/%q, want %q/%q", p.ID, p.Kind, tc.wantID, tc.wantKind)
			}
			if p.IsHuman {
				t.Fatal("token-derived principal must never be human")
			}
			if p.ScopeProject != tc.wantScope {
				t.Fatalf("ScopeProject = %q, want %q", p.ScopeProject, tc.wantScope)
			}
			if !slices.Equal(p.Projects, tc.wantProjects) {
				t.Fatalf("Projects = %v, want %v", p.Projects, tc.wantProjects)
			}
			if p.BindingEnforced != tc.wantBinding {
				t.Fatalf("BindingEnforced = %v, want %v", p.BindingEnforced, tc.wantBinding)
			}
			if p.Proxy != tc.wantProxy {
				t.Fatalf("Proxy = %v, want %v", p.Proxy, tc.wantProxy)
			}
		})
	}
}

func TestPrincipalPipelineTrustChangerAndBindings(t *testing.T) {
	p, _ := pipelinePrincipal(t, config.TokenEntry{Name: "tc", Value: "v", Project: "alpha", TrustChanger: true}, "", "")
	if !p.TrustChanger {
		t.Fatal("trust_changer must flow from config into the principal")
	}
	if !trustChangeBindingOK(p, Resource{Project: "alpha"}) {
		t.Fatal("trust_changer scoped to alpha must act on alpha")
	}
	if trustChangeBindingOK(p, Resource{Project: "beta"}) {
		t.Fatal("trust_changer scoped to alpha must not act on beta")
	}

	m, _ := pipelinePrincipal(t, config.TokenEntry{Name: "m", Value: "v", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}}}, "", "")
	if !trustChangeBindingOK(m, Resource{Project: "alpha"}) || trustChangeBindingOK(m, Resource{Project: "beta"}) {
		t.Fatal("maintainer binding must authorize only its own project")
	}
	v, _ := pipelinePrincipal(t, config.TokenEntry{Name: "vw", Value: "v", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}}, "", "")
	if trustChangeBindingOK(v, Resource{Project: "alpha"}) {
		t.Fatal("viewer binding must not authorize trust change")
	}
}

func TestPrincipalPipelineStickyBindingAfterScopeNarrowing(t *testing.T) {
	p, _ := pipelinePrincipal(t, config.TokenEntry{Name: "m", Value: "v", Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleMaintainer}}}, "alpha", "")
	if len(p.Bindings) != 0 {
		t.Fatalf("scope alpha must narrow beta-only bindings to none, got %v", p.Bindings)
	}
	if !isBindingPrincipal(p) {
		t.Fatal("narrowing Bindings to empty must not flip isBindingPrincipal to false")
	}
	if IsOwnerPrincipal(p, "alpha") || IsOwnerPrincipal(p, "beta") {
		t.Fatal("a narrowed-to-empty binding principal must own nothing")
	}
}

func TestPrincipalPipelineRejectsUnknownKind(t *testing.T) {
	cfg := &config.Config{Tokens: []config.TokenEntry{{Name: "x", Value: "v", Kind: "human"}}}
	if err := cfg.ValidateTokens(); err == nil {
		t.Fatal("ValidateTokens must reject a kind outside the closed enum")
	}
	if _, err := cfg.ResolveTokenScopes(); err == nil {
		t.Fatal("ResolveTokenScopes must fail for an unknown kind")
	}
}

func TestPrincipalPipelineConsumerIsNeverOwnerOrWriter(t *testing.T) {
	c := ConsumerHumanPrincipal("ann", []string{"alpha"})
	if c.IsHuman {
		t.Fatal("consumer must not be host human")
	}
	if IsOwnerPrincipal(c, "alpha") {
		t.Fatal("consumer must never own a project")
	}
	eng := NewEngine(model.PolicyConfig{}, []model.Project{{Slug: "alpha"}})
	dec := eng.Evaluate(context.Background(), Request{Principal: c, Action: ActionTicketFile, Resource: Resource{Project: "alpha"}})
	if dec.Allowed {
		t.Fatalf("consumer ticket:file must be denied: %+v", dec)
	}
}

// matrixProjects are the slugs every matrix invariant is checked against. "gamma" is never
// bound or declared by any token, so it exercises the out-of-reach side of every check.
var matrixProjects = []string{"alpha", "beta", "gamma"}

// TestPrincipalPipelineCartesianMatrix crosses token kind x binding shape x Projects x
// TrustChanger x trusted X-Scope-Project, runs each combination through the production
// config pipeline, and asserts invariants that must hold for every combination.
func TestPrincipalPipelineCartesianMatrix(t *testing.T) {
	kinds := []string{"", "project", "jail", "poller", "bridge"}
	bindingShapes := map[string][]model.ProjectBinding{
		"none":             nil,
		"maintainer-a":     {{Project: "alpha", Role: model.RoleMaintainer}},
		"viewer-a":         {{Project: "alpha", Role: model.RoleViewer}},
		"maint-b+viewer-a": {{Project: "beta", Role: model.RoleMaintainer}, {Project: "alpha", Role: model.RoleViewer}},
	}
	bindingNames := []string{"none", "maintainer-a", "viewer-a", "maint-b+viewer-a"}
	projectSets := map[string][]string{
		"none":       nil,
		"alpha":      {"alpha"},
		"alpha+beta": {"alpha", "beta"},
	}
	projectNames := []string{"none", "alpha", "alpha+beta"}
	scopes := []string{"", "alpha", "beta", "gamma"}

	for _, kind := range kinds {
		for _, bname := range bindingNames {
			for _, pname := range projectNames {
				for _, tc := range []bool{false, true} {
					for _, scope := range scopes {
						entry := config.TokenEntry{
							Name:         "tok",
							Value:        "v",
							Kind:         kind,
							Projects:     slices.Clone(projectSets[pname]),
							Bindings:     slices.Clone(bindingShapes[bname]),
							TrustChanger: tc,
						}
						if kind == "jail" {
							entry.Jail = "lane-1"
						}
						label := kind + "/" + bname + "/" + pname + "/tc=" + map[bool]string{false: "no", true: "yes"}[tc] + "/scope=" + scope
						t.Run(label, func(t *testing.T) {
							checkMatrixInvariants(t, entry, scope, bindingShapes[bname], projectSets[pname])
						})
					}
				}
			}
		}
	}
}

// checkMatrixInvariants asserts the invariants of one matrix cell. Expectations derive from the
// config inputs and the trusted scope, never from the principal under test. Reach is the token's
// declared projects plus its binding projects, matching how ResolveTokenScopes bounds a token.
// Bindings narrow by the raw trusted header, while ScopeProject only sticks within reach.
func checkMatrixInvariants(t *testing.T, entry config.TokenEntry, scope string, bindings []model.ProjectBinding, projects []string) {
	t.Helper()
	p, _ := pipelinePrincipal(t, entry, scope, "")

	// The config keeps only bindings whose project is in the legacy projects list (when one is
	// set), and with bindings the token is bounded by those binding projects.
	kept := slices.Clone(bindings)
	if len(projects) > 0 {
		kept = slices.DeleteFunc(kept, func(b model.ProjectBinding) bool { return !slices.Contains(projects, b.Project) })
	}
	reach := slices.Clone(projects)
	if len(kept) > 0 {
		reach = nil
		for _, b := range kept {
			if !slices.Contains(reach, b.Project) {
				reach = append(reach, b.Project)
			}
		}
	}
	wantScope := ""
	if scope != "" && (len(reach) == 0 || slices.Contains(reach, scope)) {
		wantScope = scope
	}
	effBindings := slices.Clone(kept)
	if scope != "" {
		effBindings = slices.DeleteFunc(effBindings, func(b model.ProjectBinding) bool { return b.Project != scope })
	}

	if p.IsHuman {
		t.Fatal("token-derived principal must never be human")
	}
	if p.TrustChanger != entry.TrustChanger {
		t.Fatalf("TrustChanger = %v, want %v", p.TrustChanger, entry.TrustChanger)
	}
	if len(bindings) > 0 != p.BindingEnforced || len(bindings) > 0 != isBindingPrincipal(p) {
		t.Fatalf("binding enforcement: configured=%v BindingEnforced=%v isBinding=%v", len(bindings) > 0, p.BindingEnforced, isBindingPrincipal(p))
	}
	if !sameBindings(p.Bindings, effBindings) {
		t.Fatalf("Bindings = %v, want scope-narrowed %v", p.Bindings, effBindings)
	}
	if p.ScopeProject != wantScope {
		t.Fatalf("ScopeProject = %q, want %q", p.ScopeProject, wantScope)
	}

	binding := isBindingPrincipal(p)
	for _, slug := range matrixProjects {
		maintainer := slices.Contains(effBindings, model.ProjectBinding{Project: slug, Role: model.RoleMaintainer})
		owner := IsOwnerPrincipal(p, slug)
		switch {
		case p.Kind == PrincipalBridge || p.Kind == PrincipalConsumer:
			if owner {
				t.Fatalf("%s principal must never own %s", p.Kind, slug)
			}
		case binding:
			if owner != maintainer {
				t.Fatalf("binding IsOwnerPrincipal(%s) = %v, want maintainer pair %v", slug, owner, maintainer)
			}
		case wantScope != "" && owner && slug != wantScope:
			t.Fatalf("scoped principal %q owns %s outside scope", wantScope, slug)
		}

		visible := projectVisibleToPrincipal(slug, p)
		if wantScope != "" && visible != (wantScope == slug) {
			t.Fatalf("visible(%s) = %v under scope %q", slug, visible, wantScope)
		}
		if wantScope == "" && len(reach) > 0 && visible != slices.Contains(reach, slug) {
			t.Fatalf("visible(%s) = %v, want reach %v", slug, visible, reach)
		}

		if p.TrustChanger {
			ok := trustChangeBindingOK(p, Resource{Project: slug})
			switch {
			case binding:
				if ok != maintainer {
					t.Fatalf("trustChangeBindingOK(%s) = %v, want maintainer %v", slug, ok, maintainer)
				}
			case wantScope != "" && slug != wantScope:
				if ok {
					t.Fatalf("trust_changer scoped to %q must not act on %s", wantScope, slug)
				}
			case len(reach) > 0 && !slices.Contains(reach, slug):
				if ok {
					t.Fatalf("trust_changer bound to %v must not act on %s", reach, slug)
				}
			}
		}
	}
}

// TestPrincipalPipelineTrustChangerMultiProjectNarrowedByHeader pins the trusted-scope narrowing
// of a multi-project trust_changer token: the header selects one bound project and nothing else.
func TestPrincipalPipelineTrustChangerMultiProjectNarrowedByHeader(t *testing.T) {
	entry := config.TokenEntry{Name: "tc", Value: "v", Projects: []string{"alpha", "beta"}, TrustChanger: true}
	p, _ := pipelinePrincipal(t, entry, "beta", "")
	if p.ScopeProject != "beta" {
		t.Fatalf("ScopeProject = %q, want beta", p.ScopeProject)
	}
	if !trustChangeBindingOK(p, Resource{Project: "beta"}) {
		t.Fatal("trust_changer narrowed to beta must act on beta")
	}
	if trustChangeBindingOK(p, Resource{Project: "alpha"}) {
		t.Fatal("trust_changer narrowed to beta must not act on alpha")
	}

	// An out-of-reach header is dropped, leaving the full bound list in place.
	p, _ = pipelinePrincipal(t, entry, "gamma", "")
	if p.ScopeProject != "" {
		t.Fatalf("out-of-reach header must not scope, got %q", p.ScopeProject)
	}
	if !trustChangeBindingOK(p, Resource{Project: "alpha"}) || trustChangeBindingOK(p, Resource{Project: "gamma"}) {
		t.Fatal("unscoped multi-project trust_changer must act only on its bound projects")
	}
}

// TestPrincipalPipelineStickyBindingNonParticipant proves stickiness on non-participant kinds.
// A poller bound to beta whose bindings are invalidated by an out-of-reach trusted header ends up
// with no Bindings. It must stay binding-enforced, own nothing, and not regain ownership of beta
// through its bound project list.
func TestPrincipalPipelineStickyBindingNonParticipant(t *testing.T) {
	for _, kind := range []string{"poller", "bridge", "jail"} {
		t.Run(kind, func(t *testing.T) {
			entry := config.TokenEntry{Name: "gh", Value: "v", Kind: kind, Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleMaintainer}}}
			if kind == "jail" {
				entry.Jail = "lane-1"
			}
			p, _ := pipelinePrincipal(t, entry, "gamma", "")
			if len(p.Bindings) != 0 || !p.BindingEnforced {
				t.Fatalf("invalidated %s: Bindings=%v BindingEnforced=%v", kind, p.Bindings, p.BindingEnforced)
			}
			if !isBindingPrincipal(p) {
				t.Fatal("narrowing Bindings to empty must not flip isBindingPrincipal to false")
			}
			for _, slug := range matrixProjects {
				if IsOwnerPrincipal(p, slug) {
					t.Fatalf("binding-enforced %s must not own %s", kind, slug)
				}
			}
		})
	}
}

// TestPrincipalPipelineStickyBindingNoHubReach proves a poller with no declared projects and no
// bindings is still hub-level, while a binding-enforced poller never gains hub-level ownership.
func TestPrincipalPipelineStickyBindingNoHubReach(t *testing.T) {
	bare, _ := pipelinePrincipal(t, config.TokenEntry{Name: "gh", Value: "v", Kind: "poller"}, "", "")
	if !IsOwnerPrincipal(bare, "alpha") {
		t.Fatal("unscoped poller without bindings keeps hub-level reach")
	}
	bound, _ := pipelinePrincipal(t, config.TokenEntry{Name: "gh", Value: "v", Kind: "poller", Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleViewer}}}, "gamma", "")
	if IsOwnerPrincipal(bound, "beta") || IsOwnerPrincipal(bound, "alpha") {
		t.Fatal("binding-enforced poller must not gain hub-level ownership")
	}
}

// TestPrincipalPipelineHubScopeConfinesVisibility proves a hub token confined by the trusted
// header sees only its scope project.
func TestPrincipalPipelineHubScopeConfinesVisibility(t *testing.T) {
	p, _ := pipelinePrincipal(t, config.TokenEntry{Name: "hub", Value: "v"}, "alpha", "")
	if !projectVisibleToPrincipal("alpha", p) {
		t.Fatal("hub token scoped to alpha must see alpha")
	}
	if projectVisibleToPrincipal("beta", p) {
		t.Fatal("hub token scoped to alpha must not see beta")
	}
	if IsOwnerPrincipal(p, "beta") {
		t.Fatal("hub token scoped to alpha must not own beta")
	}
}

// sameBindings reports whether a and b hold the same (project, role) pairs regardless of order.
func sameBindings(a, b []model.ProjectBinding) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// A human principal carrying a trusted ScopeProject must not see projects
// outside that scope; an unscoped human still sees every project.
func TestProjectVisibleToPrincipalHumanHonorsScope(t *testing.T) {
	scoped := HumanPrincipal()
	scoped.ScopeProject = "alpha"
	scoped.Projects = []string{"alpha"}
	if !projectVisibleToPrincipal("alpha", scoped) {
		t.Fatal("scoped human must see its own project")
	}
	if projectVisibleToPrincipal("beta", scoped) {
		t.Fatal("scoped human must not see a project outside ScopeProject")
	}
	unscoped := HumanPrincipal()
	if !projectVisibleToPrincipal("beta", unscoped) {
		t.Fatal("unscoped human must see every project")
	}
}
