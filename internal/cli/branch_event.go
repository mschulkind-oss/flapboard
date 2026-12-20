package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// cmdBranchEvent posts one branch change to POST /v1/branch-events. It never falls back to inbox.
func cmdBranchEvent(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard branch-event --project <slug> --repository <repo> --branch <name> --old-revision <rev> --new-revision <rev> [--as <actor>] [--json]"
	fs := flag.NewFlagSet("branch-event", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	project := fs.String("project", "", "adopted project the branch belongs to (required)")
	repository := fs.String("repository", "", "repository as the caller names it (required)")
	branch := fs.String("branch", "", "branch name (required)")
	oldRev := fs.String("old-revision", "", "full revision before the change; all zeros when the branch was created (required)")
	newRev := fs.String("new-revision", "", "full revision after the change; all zeros when the branch was deleted (required)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), usage)
	}
	if strings.TrimSpace(*project) == "" {
		return errors.New("--project is required (branch events never fall back to inbox)\n" + usage)
	}
	for name, v := range map[string]string{"--repository": *repository, "--branch": *branch, "--old-revision": *oldRev, "--new-revision": *newRev} {
		if strings.TrimSpace(v) == "" {
			return fmt.Errorf("%s is required\n%s", name, usage)
		}
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	body := map[string]any{
		"project":      strings.ToLower(strings.TrimSpace(*project)),
		"repository":   *repository,
		"branch":       *branch,
		"old_revision": *oldRev,
		"new_revision": *newRev,
	}
	var out model.Event
	if err := c.doJSON("POST", "/v1/branch-events", body, "", &out); err != nil {
		var se *httpStatusError
		if errors.As(err, &se) && se.statusCode == 404 && se.code == "" {
			return errors.New("this hub predates branch events; upgrade the hub to post branch changes")
		}
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "branch %s %s in %s: %s..%s recorded at %s\n",
		out.Payload["branch"], out.Project, out.Payload["repository"],
		shortRev(out.Payload["old_revision"]), shortRev(out.Payload["new_revision"]), out.Cursor())
	return nil
}

func shortRev(v any) string {
	s, _ := v.(string)
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
