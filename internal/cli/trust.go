package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func printTrustUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `usage: flapboard trust <subcommand> [flags]

  set      flapboard trust set <ticket> [--comment <cid>] --trust <trusted|peer|untrusted> --reason <text> [--json]
  history  flapboard trust history <ticket> [--comment <cid>] [--json]
`)
}

// cmdTrust dispatches the `trust` command group (ticket and comment trust changes and their history).
func cmdTrust(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printTrustUsage(stdout)
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "set":
		return cmdTrustSet(rest, stdout, stderr)
	case "history":
		return cmdTrustHistory(rest, stdout, stderr)
	case "help", "-h", "--help":
		printTrustUsage(stdout)
		return nil
	default:
		return fmt.Errorf("unknown trust subcommand %q (expected set or history)", sub)
	}
}

// trustTargetRoute returns the dedicated route path for a ticket, or a comment when cid is set.
func trustTargetRoute(id, cid, suffix string) string {
	path := "/v1/tickets/" + url.PathEscape(id)
	if cid != "" {
		path += "/comments/" + url.PathEscape(cid)
	}
	return path + suffix
}

// parseTrustTarget reads one positional ticket ID (or --ticket-style flag) plus an optional --comment.
func parseTrustTarget(name string, args []string, fs *flag.FlagSet, comment *string) (string, string, error) {
	var positional []string
	rest := args
	for len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		positional = append(positional, rest[0])
		rest = rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return "", "", err
	}
	positional = append(positional, fs.Args()...)
	if len(positional) != 1 {
		return "", "", fmt.Errorf("usage: flapboard trust %s <ticket> [--comment <cid>]: exactly one ticket ID is required", name)
	}
	id := strings.TrimSpace(positional[0])
	if id == "" {
		return "", "", errors.New("a ticket ID is required")
	}
	cid := ""
	if raw := strings.TrimSpace(*comment); raw != "" {
		if _, ok := model.ParseCommentSeq(raw); !ok {
			return "", "", fmt.Errorf("--comment %q is not a valid comment ID (expected cN, e.g. c3)", raw)
		}
		cid = model.NormalizeCommentID(raw)
	}
	return id, cid, nil
}

func cmdTrustSet(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("trust set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	comment := fs.String("comment", "", "comment ID (cN) to change instead of the ticket")
	trust := fs.String("trust", "", "new trust level: trusted, peer, or untrusted (required)")
	reason := fs.String("reason", "", "why the trust level changes (required)")
	jsonOut := fs.Bool("json", false, "output the API response as JSON")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard trust set <ticket> [--comment <cid>] --trust <trusted|peer|untrusted> --reason <text> [--json]")
		fs.PrintDefaults()
	}
	id, cid, err := parseTrustTarget("set", args, fs, comment)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*trust) == "" {
		return errors.New("--trust is required (trusted, peer, or untrusted)")
	}
	level, err := model.NormalizeTrust(*trust)
	if err != nil {
		return fmt.Errorf("--trust: %w", err)
	}
	why := strings.TrimSpace(*reason)
	if why == "" {
		return errors.New("--reason is required and must be non-empty")
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	// The body carries only the requested level and reason; the hub derives attribution itself.
	route := trustTargetRoute(id, cid, "/trust")
	body := map[string]string{"trust": level, "reason": why}
	var raw json.RawMessage
	if err := c.doJSON(http.MethodPost, route, body, "", &raw); err != nil {
		return dedicatedRouteSkewError(err, "POST "+route)
	}
	if *jsonOut {
		return writeRawIndentedJSON(stdout, raw)
	}
	var resp struct {
		TrustChange model.TrustChange `json:"trust_change"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("decode trust response: %w", err)
	}
	target := id
	if cid != "" {
		target = id + " " + cid
	}
	_, _ = fmt.Fprintf(stdout, "%s: %s -> %s\n", target, trustLabel(resp.TrustChange.OldTrust), resp.TrustChange.NewTrust)
	return nil
}

func cmdTrustHistory(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("trust history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	comment := fs.String("comment", "", "comment ID (cN) whose history to show instead of the ticket's")
	jsonOut := fs.Bool("json", false, "output the API response as JSON")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard trust history <ticket> [--comment <cid>] [--json]")
		fs.PrintDefaults()
	}
	id, cid, err := parseTrustTarget("history", args, fs, comment)
	if err != nil {
		return err
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	route := trustTargetRoute(id, "", "/trust-history")
	if cid != "" {
		route += "?comment=" + url.QueryEscape(cid)
	}
	var raw json.RawMessage
	if err := c.doJSON(http.MethodGet, route, nil, "", &raw); err != nil {
		return dedicatedRouteSkewError(err, "GET "+trustTargetRoute(id, "", "/trust-history"))
	}
	if *jsonOut {
		return writeRawIndentedJSON(stdout, raw)
	}
	var resp struct {
		Entries []model.TrustChange `json:"entries"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("decode trust history: %w", err)
	}
	if len(resp.Entries) == 0 {
		_, _ = fmt.Fprintf(stdout, "no trust changes recorded for %s\n", trustHistoryTargetLabel(id, cid))
		return nil
	}
	for _, e := range resp.Entries {
		target := "ticket"
		if e.TargetKind == model.TrustTargetComment {
			target = "comment " + e.CommentID
		}
		source := e.SourceRef
		if source == "" {
			source = "-"
		}
		_, _ = fmt.Fprintf(stdout, "%s  %s  %s -> %s  actor=%s (%s)  source=%s  reason=%s\n",
			e.ChangedAt.UTC().Format(time.RFC3339), target, trustLabel(e.OldTrust), e.NewTrust,
			e.Actor, e.ActorKind, source, e.Reason)
	}
	return nil
}

// trustLabel shows an unset prior trust explicitly instead of an empty string.
func trustLabel(level string) string {
	if level == "" {
		return "(unset)"
	}
	return level
}

func trustHistoryTargetLabel(id, cid string) string {
	if cid != "" {
		return id + " " + cid
	}
	return id
}
