package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// triageStub is a minimal hub stand-in for POST /v1/tickets/{id}/triage-complete.
type triageStub struct {
	mu       sync.Mutex
	status   int
	body     string
	gotPath  string
	gotBody  string
	gotActor string
	calls    int
}

func (s *triageStub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls++
		s.gotPath = r.Method + " " + r.URL.Path
		s.gotBody = string(raw)
		s.gotActor = r.Header.Get("X-Actor")
		status, body := s.status, s.body
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func runTriageStub(t *testing.T, status int, body string, args ...string) (int, string, string, *triageStub) {
	t.Helper()
	stub := &triageStub{status: status, body: body}
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	full := append([]string{"policy", "triage-complete"}, args...)
	full = append(full, "--url", ts.URL, "--token", "tok")
	var out, errBuf bytes.Buffer
	code := Run(full, nil, &out, &errBuf)
	return code, out.String(), errBuf.String(), stub
}

const triageAllowBody = `{
  "ticket": {"id": "PROJ-7", "display_id": "PROJ-7-bug-slug", "lifecycle_state": "building"},
  "decision": {"effect": "allow", "allowed": true, "origin": "verified-defect:bug", "rationale": "ok",
    "matched_rules": [{"id": "verified-defect:bug", "origin": "default", "effect": "allow"}]},
  "from_lifecycle": "triaging",
  "to_lifecycle": "building",
  "lifecycle_event": "triage_complete"
}`

const triageDeniedBody = `{
  "code": "triage_denied",
  "error": "unverified defect stays in investigation",
  "hint": "record a defect verification with verify-defect",
  "decision": {"effect": "deny", "allowed": false, "origin": "default", "rationale": "unverified defect stays in investigation"},
  "ticket": {"id": "PROJ-7", "display_id": "PROJ-7-bug-slug", "lifecycle_state": "triaging"}
}`

func TestCLIPolicyTriageCompleteTextAndTicketSelection(t *testing.T) {
	code, out, errBuf, stub := runTriageStub(t, http.StatusOK, triageAllowBody, "PROJ-7", "--as", "agent-1")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf)
	}
	if stub.gotPath != "POST /v1/tickets/PROJ-7/triage-complete" {
		t.Errorf("path = %q", stub.gotPath)
	}
	if strings.TrimSpace(stub.gotBody) != "{}" {
		t.Errorf("body = %q, want {}", stub.gotBody)
	}
	if stub.gotActor != "agent-1" {
		t.Errorf("X-Actor = %q, want agent-1", stub.gotActor)
	}
	for _, want := range []string{"PROJ-7-bug-slug", "triaging -> building", "verified-defect:bug", "building"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q:\n%s", want, out)
		}
	}

	// --ticket flag selects the same ticket.
	code, _, errBuf, stub = runTriageStub(t, http.StatusOK, triageAllowBody, "--ticket", "PROJ-7")
	if code != 0 || stub.gotPath != "POST /v1/tickets/PROJ-7/triage-complete" {
		t.Fatalf("--ticket exit=%d path=%q stderr=%s", code, stub.gotPath, errBuf)
	}
}

func TestCLIPolicyTriageCompleteRejectsBadTicketArgs(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"A-1", "B-2"},
		{"A-1", "--ticket", "B-2"},
	} {
		code, _, _, stub := runTriageStub(t, http.StatusOK, triageAllowBody, args...)
		if code == 0 {
			t.Errorf("args %v: exit 0, want failure", args)
		}
		if stub.calls != 0 {
			t.Errorf("args %v: made %d requests, want none", args, stub.calls)
		}
	}
}

func TestCLIPolicyTriageCompleteJSONOutput(t *testing.T) {
	code, out, errBuf, _ := runTriageStub(t, http.StatusOK, triageAllowBody, "PROJ-7", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("json output: %v\n%s", err, out)
	}
	if got["from_lifecycle"] != "triaging" || got["to_lifecycle"] != "building" {
		t.Errorf("json = %v", got)
	}
}

func TestCLIPolicyTriageCompleteDeniedExitsNonZero(t *testing.T) {
	code, out, errBuf, _ := runTriageStub(t, http.StatusConflict, triageDeniedBody, "PROJ-7")
	if code == 0 {
		t.Fatalf("denied exit = 0, want non-zero; stdout=%s", out)
	}
	if strings.Contains(out, "building") {
		t.Errorf("denied output must not claim a queued build: %s", out)
	}
	for _, want := range []string{"unverified defect stays in investigation", "verify-defect"} {
		if !strings.Contains(errBuf, want) {
			t.Errorf("denied stderr missing %q: %s", want, errBuf)
		}
	}

	code, out, _, _ = runTriageStub(t, http.StatusConflict, triageDeniedBody, "PROJ-7", "--json")
	if code == 0 {
		t.Fatalf("denied --json exit = 0, want non-zero")
	}
	if !strings.Contains(out, `"triage_denied"`) || !strings.Contains(out, `"decision"`) {
		t.Errorf("denied --json must print structured payload: %s", out)
	}
}

func TestCLIPolicyTriageCompleteOlderHubSkew(t *testing.T) {
	// A bare 404 (no error code) means the route is missing on an older hub.
	code, _, errBuf, _ := runTriageStub(t, http.StatusNotFound, "404 page not found\n", "PROJ-7")
	if code == 0 {
		t.Fatalf("skew exit = 0, want non-zero")
	}
	if !strings.Contains(errBuf, "version skew") || !strings.Contains(errBuf, "nothing was written") {
		t.Errorf("skew hint missing: %s", errBuf)
	}

	// A coded 404 (ticket genuinely absent) is not a skew.
	code, _, errBuf, _ = runTriageStub(t, http.StatusNotFound, `{"code":"not_found","error":"ticket not found"}`, "PROJ-7")
	if code == 0 {
		t.Fatalf("not-found exit = 0, want non-zero")
	}
	if strings.Contains(errBuf, "version skew") {
		t.Errorf("coded 404 must not be reported as skew: %s", errBuf)
	}
}
