package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNextStepsProjectNotFound(t *testing.T) {
	steps := nextSteps(fmt.Errorf("project %q not found", "widgets"), "show")
	joined := strings.Join(steps, "\n")
	for _, want := range []string{"flapboard adopt widgets", "flapboard file --siding widgets", "flapboard projects --query widgets"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %q", want, joined)
		}
	}
}

func TestNextStepsAuthAndScope(t *testing.T) {
	t.Setenv("FLAPBOARD_AUTH", "")
	unauth := nextSteps(&httpStatusError{statusCode: http.StatusUnauthorized, msg: "x"}, "list")
	if j := strings.Join(unauth, "\n"); !strings.Contains(j, "flapboard doctor --client") || !strings.Contains(j, "owner handoff") {
		t.Fatalf("401 steps = %q", j)
	}
	t.Setenv("FLAPBOARD_AUTH", "proxy")
	proxy := nextSteps(&httpStatusError{statusCode: http.StatusUnauthorized, msg: "x"}, "list")
	if j := strings.Join(proxy, "\n"); !strings.Contains(j, "X-Actor") {
		t.Fatalf("proxy 401 steps = %q", j)
	}
	scope := nextSteps(&httpStatusError{statusCode: http.StatusForbidden, code: "project_out_of_scope", msg: "x"}, "file")
	if j := strings.Join(scope, "\n"); !strings.Contains(j, "owner handoff") {
		t.Fatalf("403 steps = %q", j)
	}
	server := nextSteps(&httpStatusError{statusCode: http.StatusForbidden, code: "read_only", msg: "x", hint: "restart"}, "file")
	if len(server) == 0 || server[0] != "restart" {
		t.Fatalf("server hint should lead: %q", server)
	}
}

func TestNextStepsUnreachableAndFlags(t *testing.T) {
	unreachable := nextSteps(&url.Error{Op: "Get", URL: "http://x", Err: errors.New("connection refused")}, "list")
	if j := strings.Join(unreachable, "\n"); !strings.Contains(j, "flapboard serve") {
		t.Fatalf("unreachable steps = %q", j)
	}
	flagSteps := nextSteps(errors.New("flag provided but not defined: -bogus"), "list")
	if len(flagSteps) != 1 || flagSteps[0] != "flapboard list --help  (see the valid flags)" {
		t.Fatalf("flag steps = %q", flagSteps)
	}
	if got := nextSteps(errors.New("something else"), "list"); got != nil {
		t.Fatalf("unexpected steps %q", got)
	}
}

func TestRunPrintsNextStepOnStderr(t *testing.T) {
	var out, errBuf bytes.Buffer
	rc := Run([]string{"list", "--bogus-flag"}, strings.NewReader(""), &out, &errBuf)
	if rc == 0 {
		t.Fatalf("expected failure")
	}
	if out.Len() != 0 && strings.Contains(out.String(), "next:") {
		t.Fatalf("next step leaked to stdout: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "next: flapboard list --help") {
		t.Fatalf("stderr missing next step: %q", errBuf.String())
	}
}

func TestDoctorRepairHints(t *testing.T) {
	if got := doctorRepair("token-perms", errors.New("/tmp/tok has mode 644 (expected 0600)"), ""); got != "chmod 0600 /tmp/tok" {
		t.Fatalf("token-perms hint = %q", got)
	}
	for _, name := range []string{"config", "store", "tokens", "sqlite", "sqlite+fts5", "bind_addr", "bind_addr[1]", "client_url", "health", "auth", "token", "other"} {
		if got := doctorRepair(name, errors.New("boom"), "/d"); strings.TrimSpace(got) == "" {
			t.Fatalf("%s: empty hint", name)
		}
	}
}

func TestNextStepsHubProjectNotAdopted(t *testing.T) {
	for _, msg := range []string{
		`project_not_adopted (404): project not adopted: "widgets" (omit --project to file into inbox, or run 'flapboard adopt widgets')`,
		`not_found (404): project "widgets" is not adopted`,
		`target project "widgets" is not adopted`,
	} {
		steps := nextSteps(errors.New(msg), "move")
		if j := strings.Join(steps, "\n"); !strings.Contains(j, "flapboard adopt widgets") {
			t.Fatalf("%q: steps = %q", msg, j)
		}
	}
}

func TestDoctorJSONAndHumanCarryRepairCommands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN_FILE", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	// Closed port: health fails with a repair command in both output modes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	_ = ln.Close()

	var out, errBuf bytes.Buffer
	_ = Run([]string{"doctor", "--client", "--url", dead, "--token", "fb_x", "--json"}, strings.NewReader(""), &out, &errBuf)
	var summary struct {
		Checks []doctorCheck `json:"checks"`
	}
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil {
		t.Fatalf("doctor --json not valid JSON: %v\n%s", err, out.String())
	}
	sawFailing := false
	for _, c := range summary.Checks {
		if c.OK {
			if c.Hint != "" {
				t.Fatalf("passing check %s has hint %q", c.Name, c.Hint)
			}
			continue
		}
		sawFailing = true
		if strings.TrimSpace(c.Hint) == "" {
			t.Fatalf("failing check %s has no hint in --json", c.Name)
		}
	}
	if !sawFailing {
		t.Fatalf("expected a failing check, got %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	_ = Run([]string{"doctor", "--client", "--url", "not a url", "--token", "fb_x"}, strings.NewReader(""), &out, &errBuf)
	if !strings.Contains(out.String(), "fix: ") || !strings.Contains(out.String(), "flapboard doctor --client --url http://127.0.0.1:8311") {
		t.Fatalf("human output lacks fix: repair command:\n%s", out.String())
	}
}

func TestDoJSONDecodesHintFromHTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"unauthorized","error":"missing or invalid bearer token","hint":"set FLAPBOARD_TOKEN_FILE to a valid token"}`))
	}))
	defer ts.Close()
	c, err := newClientWithStderr(ts.URL, "fb_bad", "", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	err = c.doJSON(http.MethodGet, "/v1/projects", nil, "", &out)
	var hs *httpStatusError
	if !errors.As(err, &hs) || hs.hint != "set FLAPBOARD_TOKEN_FILE to a valid token" || hs.code != "unauthorized" {
		t.Fatalf("doJSON err = %#v", err)
	}
	if j := strings.Join(nextSteps(err, "list"), "\n"); !strings.Contains(j, "set FLAPBOARD_TOKEN_FILE to a valid token") {
		t.Fatalf("server hint not surfaced: %q", j)
	}
}
