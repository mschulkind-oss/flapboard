package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const deferUsageLine = `usage: flapboard defer <id> --revision <token> [--ttl <duration>] [--as project:<slug>/agent] [--json]
       flapboard defer <id> --cancel [--as project:<slug>/agent] [--json]`

func cmdDefer(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("defer", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, deferUsageLine)
		fs.PrintDefaults()
	}
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "project actor identity (e.g. project:<slug>/agent)")
	revision := fs.String("revision", "", "revision token from attention.pending or show to defer")
	ttl := fs.String("ttl", "", "deferral TTL duration (default 5m, max 24h)")
	cancel := fs.Bool("cancel", false, "cancel an active deferral for this ticket")
	asJSON := fs.Bool("json", false, "output JSON")
	if len(args) == 0 {
		return errors.New(deferUsageLine)
	}
	ids, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	var revSet, ttlSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "revision":
			revSet = true
		case "ttl":
			ttlSet = true
		}
	})
	if len(ids) != 1 || strings.TrimSpace(ids[0]) == "" {
		return errors.New("defer takes exactly one ticket ID")
	}
	id := strings.TrimSpace(ids[0])

	if *cancel {
		if revSet || ttlSet {
			return errors.New("--cancel cannot be combined with --revision or --ttl")
		}
		c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
		if err != nil {
			return err
		}
		route := "/v1/tickets/" + url.PathEscape(id) + "/defer"
		var out map[string]any
		if err := c.doJSON(http.MethodDelete, route, nil, "", &out); err != nil {
			return dedicatedRouteSkewError(err, "DELETE "+route)
		}
		if *asJSON {
			return writeIndentedJSON(stdout, out)
		}
		if cancelled, _ := out["cancelled"].(bool); cancelled {
			_, _ = fmt.Fprintf(stdout, "cancelled deferral for %v\n", out["display_id"])
		} else {
			_, _ = fmt.Fprintf(stdout, "no active deferral for %v\n", out["display_id"])
		}
		return nil
	}

	if strings.TrimSpace(*revision) == "" {
		return errors.New("--revision <token> is required (or pass --cancel)")
	}
	body := map[string]any{"revision": strings.TrimSpace(*revision)}
	if ttlSet {
		rawTTL := strings.TrimSpace(*ttl)
		if rawTTL == "" {
			return errors.New("--ttl must be a positive duration (e.g. 5m)")
		}
		d, err := time.ParseDuration(rawTTL)
		if err != nil || d <= 0 {
			return fmt.Errorf("invalid --ttl %q: must be a positive Go duration (e.g. 5m)", *ttl)
		}
		body["ttl"] = rawTTL
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	route := "/v1/tickets/" + url.PathEscape(id) + "/defer"
	var out map[string]any
	if err := c.doJSON(http.MethodPost, route, body, "", &out); err != nil {
		return dedicatedRouteSkewError(err, "POST "+route)
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	if deferred, _ := out["deferred"].(bool); deferred {
		def, _ := out["deferral"].(map[string]any)
		_, _ = fmt.Fprintf(stdout, "deferred %v until %v\n", def["display_id"], def["expires_at"])
	} else {
		_, _ = fmt.Fprintf(stdout, "no pending attention for %v (not deferred)\n", out["display_id"])
	}
	return nil
}
