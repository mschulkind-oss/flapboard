package hub

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestAdoptProjectFromInboxRouter(t *testing.T) {
	h := newSyncHub(t, true)
	pr := func(repo, title string) string {
		t.Helper()
		tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
			Project: model.InboxProject, Actor: "sync", Kind: "pr", Title: title,
			Ref:        model.ExternalRef{Adapter: "github", Key: repo + "#1", Kind: "pr"},
			Provenance: "github:" + repo, SourceRef: repo + "#1",
		})
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	file := func(title, body string, context map[string]string) string {
		t.Helper()
		tk, _, err := h.CreateTicket(CreateTicketInput{Title: title, Body: body, Actor: "triage", Context: context})
		if err != nil {
			t.Fatal(err)
		}
		return tk.ID
	}
	unrelated := pr("org/vantage", "Bump react-router-dom")
	commentOnly := file("Viewer TOC", "", nil)
	if _, _, _, err := h.AddComment(commentOnly, AddCommentInput{Body: "Ask @router", Actor: "reviewer"}); err != nil {
		t.Fatal(err)
	}
	stay := []string{
		unrelated, commentOnly, pr("fork/router", "project:router @router"),
		file("Bump chi router", "router", nil),
		file("@router-dom", "project:router_extra user@router", nil),
	}
	move := []string{
		pr("org/router", "Update dependencies"),
		file("Dispatch", "Please check (@Router).", nil),
		file("project:router/agent", "", nil),
		file("Dispatch", "", map[string]string{"repo": "git@github.com:org/router.git"}),
		file("Dispatch", "", map[string]string{"target_project": "router"}),
	}
	hits, err := h.SearchTickets("router", index.ListFilter{Projects: []string{model.InboxProject}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, hit := range hits {
		if hit.ID == unrelated {
			found = true
		}
	}
	if !found {
		t.Fatal("ordinary router search should still find react-router-dom")
	}
	_, moved, err := h.AdoptProject(AdoptProjectInput{Slug: "router", Repo: "https://github.com/Org/Router.git", FromInboxQuery: "router"})
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != len(move) {
		t.Errorf("moved %d, want %d", len(moved), len(move))
	}
	for project, ids := range map[string][]string{"inbox": stay, "router": move} {
		for _, id := range ids {
			tk, _, err := h.GetTicket(id, "")
			if err != nil || tk.Project != project || (project == "inbox" && tk.ID != id) {
				t.Errorf("%s (%s): got %s in %s, want %s; err=%v", id, tk.Title, tk.ID, tk.Project, project, err)
			}
		}
	}
	if _, moved, err := h.MoveTicket(unrelated, MoveTicketInput{TargetProject: "router", Actor: "reviewer"}); err != nil || moved.Project != "router" {
		t.Fatalf("manual move: project=%s err=%v", moved.Project, err)
	}
}

func TestMatchesAdoptionGitHubSources(t *testing.T) {
	for _, tc := range []struct {
		name, repo, provenance, key, source string
		want                                bool
	}{
		{"no destination repo", "", "github:org/router", "", "", false},
		{"unknown destination repo", "https://gitlab.com/org/router", "github:org/router", "", "", false},
		{"malformed source", "org/router", "github:router", "", "", false},
		{"conflicting provenance", "org/router", "github:org/vantage", "org/router#2", "", false},
		{"conflicting external ref", "org/router", "github:org/router", "fork/router#2", "", false},
		{"conflicting source ref", "org/router", "github:org/router", "", "org/vantage#4", false},
		{"source ref alone", "org/router", "", "", "github:org/vantage", false},
		{"matching repo", "org/router", "github:ORG/Router#2", "org/router#2", "org/router#2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tk := model.Ticket{Project: model.InboxProject, Title: "@router", Provenance: tc.provenance, SourceRef: tc.source}
			if tc.key != "" {
				tk.ExternalRef = &model.ExternalRef{Adapter: "github", Key: tc.key}
			}
			p := model.Project{Slug: "router", Repo: tc.repo}
			if got := matchesAdoption(tk, p, adoptionMention(p.Slug)); got != tc.want {
				t.Errorf("matchesAdoption = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestAdoptProjectFromInboxRechecksCanonicalTicket(t *testing.T) {
	h := newSyncHub(t, true)
	tk, _, err := h.CreateTicket(CreateTicketInput{Title: "@router", Actor: "triage"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a disk write whose index update hasn't landed yet.
	_, err = h.Store().UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Provenance = "github:org/vantage"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	_, moved, err := h.AdoptProject(AdoptProjectInput{Slug: "router", Repo: "org/router", FromInboxQuery: "router"})
	if err != nil || len(moved) != 0 {
		t.Fatalf("moved=%v err=%v", moved, err)
	}
	got, _, err := h.Store().GetTicket(tk.ID)
	if err != nil || got.ID != tk.ID || got.Project != model.InboxProject {
		t.Fatalf("canonical ticket=%s in %s err=%v", got.ID, got.Project, err)
	}
}
