package hub

import (
	"regexp"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// The usual --from-inbox <slug> must also see context and source fields, which
// aren't indexed by FTS. Other queries still narrow the candidate set.
func (h *Hub) adoptionCandidates(in AdoptProjectInput) ([]model.Ticket, error) {
	q := strings.TrimSpace(in.FromInboxQuery)
	if q == "" {
		return nil, nil
	}
	filter := index.ListFilter{Projects: []string{model.InboxProject}}
	if strings.EqualFold(q, in.Slug) {
		return h.index.ListTickets(filter)
	}
	hits, err := h.index.SearchTickets(q, filter)
	if err != nil {
		return nil, err
	}
	tickets := make([]model.Ticket, len(hits))
	for i, hit := range hits {
		tickets[i] = hit.Ticket
	}
	return tickets, nil
}

// Require a complete address, not an email, package scope or longer slug.
func adoptionMention(slug string) *regexp.Regexp {
	name := regexp.QuoteMeta(slug)
	return regexp.MustCompile(`(?i)(?:^|[\s(\[,:;])(?:project:` + name + `(?:/[a-z0-9_-]+)?|@` + name + `)(?:$|[\s)\],:;!?]|\.(?:\s|$))`)
}

var githubSourceRef = regexp.MustCompile(`^[^/\s]+/[^/\s]+#[0-9]+$`)

func matchesAdoption(t model.Ticket, p model.Project, mention *regexp.Regexp) bool {
	if t.Project != model.InboxProject {
		return false
	}
	target := strings.TrimSpace(t.Context["target_project"])
	if target != "" && !strings.EqualFold(target, p.Slug) {
		return false
	}
	repo := model.NormalizeGitHubRepo(p.Repo)
	// Every GitHub identity must agree, even if the text names this project.
	var sources []string
	if ref := t.ExternalRef; ref != nil && strings.EqualFold(ref.Adapter, "github") {
		sources = append(sources, ref.Key)
	}
	if provenance := strings.ToLower(strings.TrimSpace(t.Provenance)); strings.HasPrefix(provenance, "github:") {
		sources = append(sources, strings.TrimPrefix(provenance, "github:"))
	}
	if source := strings.ToLower(strings.TrimSpace(t.SourceRef)); strings.HasPrefix(source, "github:") || githubSourceRef.MatchString(source) {
		sources = append(sources, strings.TrimPrefix(source, "github:"))
	}
	for _, source := range sources {
		name, _, _ := strings.Cut(source, "#")
		if repo == "" || model.NormalizeGitHubRepo(name) != repo {
			return false
		}
	}
	if len(sources) > 0 || target != "" {
		return true
	}
	if repo != "" && model.NormalizeGitHubRepo(t.Context["repo"]) == repo {
		return true
	}
	return mention.MatchString(t.Title) || mention.MatchString(t.Body)
}
