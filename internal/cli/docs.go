package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md

// commandDoc is one entry in the live command index. It backs `flapboard docs`
// and `flapboard __schema` so machine-readable discovery cannot drift from the
// commands listed in --help (enforced by tests).
type commandDoc struct {
	Name     string   `json:"name"`
	Group    string   `json:"group"`
	Summary  string   `json:"summary"`
	Examples []string `json:"examples"`
}

// docsOutput is the JSON document emitted by `docs --output json` and `__schema`.
// It is a CLI Schema v1 root object (schemaVersion, name, version) so the same
// document serves `__schema` and `docs --output json`.
type docsOutput struct {
	SchemaVersion        int          `json:"schemaVersion"`
	Name                 string       `json:"name"`
	Version              string       `json:"version"`
	Description          string       `json:"description"`
	ReservedMetaCommands []string     `json:"reservedMetaCommands"`
	Commands             []commandDoc `json:"commands"`
}

var commandRegistry = []commandDoc{
	{Name: "init", Group: "Host / admin", Summary: "Initialize config, private Markdown store, and bearer token", Examples: []string{"flapboard init"}},
	{Name: "serve", Group: "Host / admin", Summary: "Run the HTTP/SSE API server and embedded read-only Web UI", Examples: []string{"flapboard serve"}},
	{Name: "reindex", Group: "Host / admin", Summary: "Rebuild SQLite + FTS5 index from canonical Markdown files", Examples: []string{"flapboard reindex"}},
	{Name: "doctor", Group: "Host / admin", Summary: "Verify config, store, token permissions, and SQLite/FTS5 health (or hub reachability with --client)", Examples: []string{"flapboard doctor"}},
	{Name: "github", Group: "Host / admin", Summary: "Check GitHub upstream readiness or enable opt-in ('github status|enable')", Examples: []string{"flapboard github status"}},
	{Name: "auth", Group: "Host / admin", Summary: "Mint a single-use human browser login URL ('auth browser')", Examples: []string{"flapboard auth browser"}},
	{Name: "paths", Group: "Host / admin", Summary: "Print resolved config, canonical store, and ephemeral index/WAL paths", Examples: []string{"flapboard paths"}},
	{Name: "seed-demo", Group: "Host / admin", Summary: "Populate a store with a fictional demo dataset for local dev", Examples: []string{"flapboard seed-demo"}},
	{Name: "adopt", Group: "Client", Summary: "Register a new project with searchable metadata (optionally pulling from inbox)", Examples: []string{"flapboard adopt <slug>"}},
	{Name: "projects", Group: "Client", Summary: "List/search projects ('projects show <slug>', 'projects update <slug>')", Examples: []string{"flapboard projects"}},
	{Name: "file", Group: "Client", Summary: "Create a new ticket", Examples: []string{"flapboard file --help"}},
	{Name: "feedback", Group: "Client", Summary: "File feedback for Flapboard into flapboard-feedback siding", Examples: []string{"flapboard feedback --help"}},
	{Name: "survey", Group: "Client", Summary: "Create or manage a targeted feedback survey (--to, --to-topic, --to-all, 'pause|resume|publish|skip')", Examples: []string{"flapboard survey --help"}},
	{Name: "comment", Group: "Client", Summary: "Add a comment/reply (--reply-to, --to, or inline @project), record a request response (--response, --keep-open), or 'comment resolve|reopen'", Examples: []string{"flapboard comment --help"}},
	{Name: "pr", Group: "Client", Summary: "Track a GitHub PR by URL ('pr track <url>') or propose a SHA-pinned PR action ('pr review|merge|close|approve-ci|create')", Examples: []string{"flapboard pr --help"}},
	{Name: "show", Group: "Client", Summary: "Display one or more tickets and their branching comment threads (--thread <cid>)", Examples: []string{"flapboard show <ID>"}},
	{Name: "list", Group: "Client", Summary: "List tickets matching filters (--requests [--self-filed] lists human requests in Needs You order)", Examples: []string{"flapboard list --help"}},
	{Name: "search", Group: "Client", Summary: "Full-text search across tickets and comments (FTS5)", Examples: []string{"flapboard search <query>"}},
	{Name: "update", Group: "Client", Summary: "Update ticket status, priority, severity, labels, title, or the Needs You rank (--human-rank, --clear-human-rank)", Examples: []string{"flapboard update --help"}},
	{Name: "move", Group: "Client", Summary: "Move a ticket to another adopted project", Examples: []string{"flapboard move --help"}},
	{Name: "attention", Group: "Client", Summary: "Show persistent unanswered tickets & replies waiting on your project(s) (--for, --include-deferred), or the cross-project Needs You queue (--human [--project])", Examples: []string{"flapboard attention --help"}},
	{Name: "ack", Group: "Client", Summary: "Acknowledge one or more tickets' latest activity without posting a comment (--as)", Examples: []string{"flapboard ack --help"}},
	{Name: "defer", Group: "Client", Summary: "Defer one ticket revision's attention wake for a bounded TTL (--revision, --ttl, --cancel)", Examples: []string{"flapboard defer <ID> --revision <token> --ttl 5m --as project:<slug>/agent", "flapboard defer <ID> --cancel --as project:<slug>/agent"}},
	{Name: "unwatch", Group: "Client", Summary: "Remove your project from a ticket's watchers and ack (alias: mute)", Examples: []string{"flapboard unwatch --help"}},
	{Name: "watch", Group: "Client", Summary: "Catch up on pending attention (--for) and stream live SSE events (--actionable drops passive acks/in_progress bounces; --compact prints one line per event; --all-events with --for sends all_events=1 to deliver every event, a no-op without --for; --grace <duration> sets the re-arm window of a secondary --ticket watch without --for, default 15s, 0s disables; --ticket <ID> without --for infers its owner from FLAPBOARD_FOR or FLAPBOARD_ACTOR)", Examples: []string{"flapboard watch --help", "flapboard watch --for <project> --actionable --compact"}},
	{Name: "graph", Group: "Client", Summary: "Show a ticket's policy-filtered dependency graph (--direction, --limit, --cursor, --json)", Examples: []string{"flapboard graph <ID>"}},
	{Name: "subscribe", Group: "Client", Summary: "Subscribe your project to a ticket's lifecycle transitions (--on, --list, --remove)", Examples: []string{"flapboard subscribe <ID> --on fulfilled"}},
	{Name: "unsubscribe", Group: "Client", Summary: "Remove your project's lifecycle subscription to a ticket", Examples: []string{"flapboard unsubscribe <ID>"}},
	{Name: "policy", Group: "Client", Summary: "Explain effective policy decisions and visible rules ('policy explain|rules')", Examples: []string{"flapboard policy rules"}},
	{Name: "trust", Group: "Client", Summary: "Change a ticket or comment trust level ('trust set', --reason required) or show its history ('trust history', --json)", Examples: []string{"flapboard trust set <ID> --trust peer --reason 'maintainer confirmed'", "flapboard trust history <ID> --comment c3 --json"}},
	{Name: "version", Group: "Discovery", Summary: "Print version", Examples: []string{"flapboard version"}},
	{Name: "docs", Group: "Discovery", Summary: "List every command grouped by task (--output json or --json for agents); 'docs sync' pushes checkout docs", Examples: []string{"flapboard docs", "flapboard docs --output json", "flapboard docs sync --project flapboard"}},
	{Name: "roadmap", Group: "Client", Summary: "Sync a checkout roadmap ('roadmap sync') or show a project's synced roadmap ('roadmap <project>', --json)", Examples: []string{"flapboard roadmap sync --project flapboard", "flapboard roadmap flapboard --json"}},
	{Name: "charter", Group: "Client", Summary: "Show a project's published charter ('charter show') or publish one from a file ('charter publish')", Examples: []string{"flapboard charter show flapboard --json", "flapboard charter publish --project flapboard --file docs/charter.md"}},
	{Name: "roadmap-version", Group: "Client", Summary: "Owner audience roadmap versions: 'roadmap-version list|publish|request-refresh|verify'", Examples: []string{"flapboard roadmap-version list flapboard --json", "flapboard roadmap-version publish --project flapboard --audience oss --file docs/roadmap.md"}},
	{Name: "__schema", Group: "Discovery", Summary: "Emit the machine-readable command schema as JSON (same data as docs --output json)", Examples: []string{"flapboard __schema"}},
}

func commandDocsDocument() docsOutput {
	cmds := make([]commandDoc, len(commandRegistry))
	copy(cmds, commandRegistry)
	return docsOutput{
		SchemaVersion:        1,
		Name:                 "flapboard",
		Version:              Version,
		Description:          "local-first cross-agent ticketing & feedback hub",
		ReservedMetaCommands: []string{"docs", "__schema"},
		Commands:             cmds,
	}
}

func writeCommandDocsJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(commandDocsDocument())
}

func cmdDocs(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "sync" {
		return cmdDocsSync(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("docs", flag.ContinueOnError)
	fs.SetOutput(stderr)
	output := fs.String("output", "table", "output format: table or json")
	asJSON := fs.Bool("json", false, "shorthand for --output json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("docs takes no positional arguments, got %q", fs.Arg(0))
	}
	if *asJSON || *output == "json" {
		return writeCommandDocsJSON(stdout)
	}
	if *output != "table" {
		return fmt.Errorf("unsupported --output %q (want table or json)", *output)
	}
	var b strings.Builder
	b.WriteString("flapboard command index (run 'flapboard docs --output json' for machine-readable output)\n")
	currentGroup := ""
	for _, c := range commandRegistry {
		if c.Group != currentGroup {
			currentGroup = c.Group
			fmt.Fprintf(&b, "\n%s:\n", currentGroup)
		}
		fmt.Fprintf(&b, "  %-10s %s\n", c.Name, c.Summary)
	}
	_, err := io.WriteString(stdout, b.String())
	return err
}

func cmdSchema(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("__schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("__schema takes no positional arguments, got %q", fs.Arg(0))
	}
	return writeCommandDocsJSON(stdout)
}
