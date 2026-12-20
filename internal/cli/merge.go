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

type mergeTicketResponse struct {
	Source struct {
		model.Ticket
		DisplayID string `json:"display_id"`
	} `json:"source"`
	Target struct {
		model.Ticket
		DisplayID string `json:"display_id"`
	} `json:"target"`
	SourceComment       model.Comment `json:"source_comment"`
	TargetComment       model.Comment `json:"target_comment"`
	TransferredWatchers []string      `json:"transferred_watchers,omitempty"`
}

func cmdMerge(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard merge <source-id>... --into <target-id> [--reason <text>] [--as <actor>]"
	// Partition leading/interleaved positional source IDs from flags so both
	// `flapboard merge A B --into C` and `flapboard merge --into C A B` work.
	var positionals, flagArgs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			// Value-taking flags consume the next token unless written --flag=value.
			if !strings.Contains(arg, "=") && arg != "--json" && arg != "-json" && arg != "-h" && arg != "--help" && arg != "-help" {
				if i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			}
			continue
		}
		positionals = append(positionals, arg)
	}

	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, usage)
		fs.PrintDefaults()
	}
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	into := fs.String("into", "", "canonical target ticket ID (required)")
	reason := fs.String("reason", "", "optional merge reason recorded on cross-reference comments")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	positionals = append(positionals, fs.Args()...)
	if len(positionals) == 0 {
		return errors.New(usage)
	}
	target := strings.TrimSpace(*into)
	if target == "" {
		return errors.New("--into target ticket ID is required")
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}

	results := make([]mergeTicketResponse, 0, len(positionals))
	for _, src := range positionals {
		var resp mergeTicketResponse
		payload := map[string]string{"into": target}
		if strings.TrimSpace(*reason) != "" {
			payload["reason"] = strings.TrimSpace(*reason)
		}
		if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(src)+"/merge", payload, "", &resp); err != nil {
			return err
		}
		results = append(results, resp)
	}

	if *asJSON {
		if len(results) == 1 {
			return writeIndentedJSON(stdout, results[0])
		}
		return writeIndentedJSON(stdout, map[string]any{"merged": results})
	}
	for _, r := range results {
		srcDisp := r.Source.DisplayID
		if srcDisp == "" {
			srcDisp = r.Source.Ticket.DisplayID()
		}
		tgtDisp := r.Target.DisplayID
		if tgtDisp == "" {
			tgtDisp = r.Target.Ticket.DisplayID()
		}
		_, _ = fmt.Fprintf(stdout, "%s -> duplicate of %s (transferred %d watcher(s))\n", srcDisp, tgtDisp, len(r.TransferredWatchers))
	}
	return nil
}
