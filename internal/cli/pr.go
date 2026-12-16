package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

const prUsage = `usage: flapboard pr <command> [flags]

Commands:
  track <url> [--project <slug>] [--direction incoming|outgoing|review_requested]
                            Track a GitHub PR by URL (creates or refreshes its ticket)
  review <id> --head-sha <sha> [--event APPROVE|COMMENT|REQUEST_CHANGES] [--body <text>]
                            Propose a SHA-pinned PR review (human approval in /outbox)
  merge <id> --head-sha <sha> [--method squash|merge|rebase] [--override-ci]
                            Propose a SHA-pinned merge (human approval in /outbox)
  close <id> --head-sha <sha> [--body <text>]
                            Propose closing the PR (human approval in /outbox)
  approve-ci <id> --head-sha <sha>
                            Propose approving CI workflow runs for the PR head
  create <id> --repo <owner/repo> --base <branch> --head <branch> --title <text> [--body <text>]
                            Propose opening a PR (human approval in /outbox)

All PR actions are queued as pending_approval; a human approves them in /outbox.
Stale head SHAs return 409 head_sha_changed; re-read the PR and propose again.
Flags: --url, --token (or FLAPBOARD_URL / FLAPBOARD_TOKEN), --as (actor), --json.
`

// prActionTypes maps `flapboard pr <verb>` onto server PR action types.
var prActionTypes = map[string]string{
	"review":     model.PRActionReview,
	"merge":      model.PRActionMerge,
	"close":      model.PRActionClose,
	"approve-ci": model.PRActionApproveCI,
	"create":     model.PRActionCreatePR,
}

func cmdPR(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stdout, prUsage)
		return nil
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, prUsage)
		return nil
	case "track":
		return cmdPRTrack(rest, stdout, stderr)
	}
	if _, ok := prActionTypes[verb]; ok {
		return cmdPRPropose(verb, rest, stdout, stderr)
	}
	return fmt.Errorf("unknown pr command %q\n%s", verb, prUsage)
}

// prFlags registers the connection flags shared by every pr subcommand.
type prFlags struct {
	baseURL, token, actor *string
	asJSON                *bool
}

func addPRFlags(fs *flag.FlagSet) prFlags {
	return prFlags{
		baseURL: fs.String("url", "", "hub URL"),
		token:   fs.String("token", "", "bearer token"),
		actor:   fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)"),
		asJSON:  fs.Bool("json", false, "output JSON"),
	}
}

func cmdPRTrack(args []string, stdout, stderr io.Writer) error {
	const usage = "usage: flapboard pr track <url> [--project <slug>] [--direction incoming|outgoing|review_requested]"
	prURL, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("pr track", flag.ContinueOnError)
	fs.SetOutput(stderr)
	conn := addPRFlags(fs)
	project := fs.String("project", "", "project slug to file the PR ticket under")
	direction := fs.String("direction", model.PRDirectionOutgoing, "incoming | outgoing | review_requested")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	prURL, err = resolveSinglePositional(prURL, fs, "PR URL is required", usage)
	if err != nil {
		return err
	}
	if strings.TrimSpace(prURL) == "" {
		return errors.New(usage)
	}
	c, err := newClientWithStderr(*conn.baseURL, *conn.token, *conn.actor, stderr)
	if err != nil {
		return err
	}
	var resp struct {
		Ticket  model.Ticket `json:"ticket"`
		Created bool         `json:"created"`
		Changed bool         `json:"changed"`
	}
	body := map[string]string{"url": prURL, "project": *project, "direction": *direction}
	if err := c.doJSON(http.MethodPost, "/v1/prs/track", body, "", &resp); err != nil {
		return err
	}
	if *conn.asJSON {
		return writeIndentedJSON(stdout, resp)
	}
	verb := "tracked"
	if !resp.Created {
		verb = "already tracked"
		if resp.Changed {
			verb = "updated"
		}
	}
	_, _ = fmt.Fprintf(stdout, "%s %s %s\n", verb, resp.Ticket.DisplayID(), prURL)
	return nil
}

func cmdPRPropose(verb string, args []string, stdout, stderr io.Writer) error {
	usage := fmt.Sprintf("usage: flapboard pr %s <id> [flags] (see flapboard pr --help)", verb)
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("pr "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	conn := addPRFlags(fs)
	headSHA := fs.String("head-sha", "", "PR head SHA the action is pinned to (required for SHA-pinned actions)")
	event := fs.String("event", "", "review event: APPROVE | COMMENT | REQUEST_CHANGES (review only)")
	method := fs.String("method", "", "merge method: squash | merge | rebase (merge only)")
	overrideCI := fs.Bool("override-ci", false, "allow merge when ci_status is not success (merge only)")
	bodyText := fs.String("body", "", "comment or review body")
	repo := fs.String("repo", "", "owner/repo to open the PR in (create only)")
	base := fs.String("base", "", "base branch (create only)")
	head := fs.String("head", "", "head branch (create only)")
	title := fs.String("title", "", "PR title (create only)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}

	req := map[string]any{"type": prActionTypes[verb]}
	if strings.TrimSpace(*headSHA) != "" {
		req["head_sha"] = strings.TrimSpace(*headSHA)
	}
	if *event != "" {
		req["review_event"] = *event
	}
	if *method != "" {
		req["merge_method"] = *method
	}
	if *overrideCI {
		req["override_ci_status"] = true
	}
	if *bodyText != "" {
		req["body"] = *bodyText
	}
	if verb == "create" {
		req["repo"], req["base_branch"], req["head_branch"], req["title"] = *repo, *base, *head, *title
	}

	c, err := newClientWithStderr(*conn.baseURL, *conn.token, *conn.actor, stderr)
	if err != nil {
		return err
	}
	var action model.PRAction
	if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/pr-actions", req, "", &action); err != nil {
		return err
	}
	if *conn.asJSON {
		return writeIndentedJSON(stdout, action)
	}
	_, _ = fmt.Fprintf(stdout, "%s %s %s", action.ID, action.Type, action.Status)
	if action.HeadSHA != "" {
		_, _ = fmt.Fprintf(stdout, " head:%s", shortSHA(action.HeadSHA))
	}
	_, _ = fmt.Fprintln(stdout)
	return nil
}

// shortSHA returns the first 7 characters of a commit SHA (or the whole value if shorter).
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
