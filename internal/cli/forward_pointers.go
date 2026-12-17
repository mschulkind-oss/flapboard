package cli

import (
	"fmt"
	"io"
	"strings"
)

// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md

// writeForwardPointers prints concrete next commands to stderr. Forward pointers
// are human-only: they never touch stdout, so --json and script-consumed stdout
// (init exports, file IDs, move mappings) stay byte-for-byte unchanged.
func writeForwardPointers(w io.Writer, steps ...string) {
	for i, s := range steps {
		prefix := "  or: "
		if i == 0 {
			prefix = "next: "
		}
		_, _ = fmt.Fprintf(w, "%s%s\n", prefix, s)
	}
}

// writeEmptyState prints an empty-result message followed by next-step pointers.
// It must be called after the stdout table has been flushed so the hint lands
// below the table header rather than above it.
func writeEmptyState(w io.Writer, msg string, steps ...string) {
	_, _ = fmt.Fprintln(w, msg)
	writeForwardPointers(w, steps...)
}

// browseListCommand returns a `flapboard list` command pre-filled with the known
// project filter. It never adds --all: without --status, every status is already
// listed, and --all cannot be combined with --status.
func browseListCommand(projects []string) string {
	cmd := "flapboard list"
	if len(projects) > 0 {
		cmd += " --project " + projects[0]
	}
	return cmd
}

// listHasFilters reports whether any board/list filter narrows the result, which
// decides between "no data yet" and "filter matched zero" empty states.
func listHasFilters(projects, statuses, kinds, labels, topics []string, reporter, boardType, updatedSince string) bool {
	return len(projects)+len(statuses)+len(kinds)+len(labels)+len(topics) > 0 ||
		reporter != "" || boardType != "" || updatedSince != ""
}

// listEmptyState returns the message and next-step pointers for a list that
// matched zero tickets. Every pointer changes the query; none repeats it.
func listEmptyState(projects, statuses []string, filtered bool) (string, []string) {
	if !filtered {
		return "no tickets in this hub yet", []string{
			"flapboard projects",
			`flapboard file --project <slug> --title "..."`,
		}
	}
	if len(statuses) > 0 {
		return "no tickets match these filters", []string{browseListCommand(projects)}
	}
	if len(projects) > 0 {
		return "no tickets match these filters", []string{
			fmt.Sprintf(`flapboard file --project %s --title "..."`, projects[0]),
			"flapboard list",
		}
	}
	return "no tickets match these filters", []string{"flapboard list"}
}

// searchEmptyState returns the message and pointers for a search with no hits.
func searchEmptyState(query string, filtered bool) (string, []string) {
	msg := fmt.Sprintf("no results for %q", query)
	if !filtered {
		return msg, []string{"flapboard list"}
	}
	cmd := "flapboard search"
	if query != "" {
		cmd += fmt.Sprintf(" %q", query)
	}
	return msg, []string{cmd + "  (drop the filters)", "flapboard list"}
}

// projectsEmptyState returns the message and pointers for an empty projects listing.
func projectsEmptyState(query, boardType string) (string, []string) {
	bt := strings.TrimSpace(boardType)
	switch {
	case query != "":
		cmd := "flapboard projects"
		if bt != "" {
			cmd += " --type " + bt
		}
		return fmt.Sprintf("no projects match %q", query), []string{cmd, "flapboard adopt <slug>"}
	case bt == "external" || bt == "siding":
		return "no " + bt + " boards yet", []string{
			`flapboard file --siding <source> --title "..."`,
			"flapboard projects",
		}
	default:
		return "no projects adopted yet", []string{"flapboard adopt <slug>"}
	}
}
