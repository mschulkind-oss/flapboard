package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// cmdReleaseEvent posts one tag or published release to POST /v1/release-events. It never falls back to inbox.
func cmdReleaseEvent(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard release-event --project <slug> --repository <repo> --tag <name> [--revision <rev>] [--release] [--name <title>] [--prerelease] [--as <actor>] [--json]"
	fs := flag.NewFlagSet("release-event", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	project := fs.String("project", "", "adopted project the tag belongs to (required)")
	repository := fs.String("repository", "", "repository as the caller names it (required)")
	tag := fs.String("tag", "", "tag name, without refs/tags/ (required)")
	revision := fs.String("revision", "", "commit the tag points to (required for a tag; optional for a release)")
	release := fs.Bool("release", false, "post a published release (release.published) instead of a tag (tag.created)")
	name := fs.String("name", "", "release title (requires --release)")
	prerelease := fs.Bool("prerelease", false, "mark the release as a prerelease (requires --release)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", fs.Arg(0), usage)
	}
	if strings.TrimSpace(*project) == "" {
		return errors.New("--project is required (release events never fall back to inbox)\n" + usage)
	}
	if strings.TrimSpace(*repository) == "" || strings.TrimSpace(*tag) == "" {
		return fmt.Errorf("--repository and --tag are required\n%s", usage)
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !*release {
		for _, f := range []string{"name", "prerelease"} {
			if set[f] {
				return fmt.Errorf("--%s is only valid with --release\n%s", f, usage)
			}
		}
		if strings.TrimSpace(*revision) == "" {
			return fmt.Errorf("--revision is required for a tag (tag.created)\n%s", usage)
		}
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	evType := "tag.created"
	body := map[string]any{
		"project":    strings.ToLower(strings.TrimSpace(*project)),
		"repository": *repository,
		"tag":        *tag,
	}
	if strings.TrimSpace(*revision) != "" {
		body["revision"] = *revision
	}
	if *release {
		evType = "release.published"
		body["type"] = evType
		body["prerelease"] = *prerelease
		if set["name"] {
			body["name"] = *name
		}
	} else {
		body["type"] = evType
	}
	var out model.Event
	if err := c.doJSON("POST", "/v1/release-events", body, "", &out); err != nil {
		var se *httpStatusError
		if errors.As(err, &se) && se.statusCode == 404 && se.code == "" {
			return errors.New("this hub predates release events; upgrade the hub to post tags and releases")
		}
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "%s %s %s in %s recorded at %s\n",
		out.Type, out.Payload["tag"], out.Project, out.Payload["repository"], out.Cursor())
	return nil
}
