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

	"github.com/mschulkind-oss/flapboard/internal/model"
)

type judgmentStub struct {
	mu       sync.Mutex
	status   int
	body     string
	gotPath  string
	gotQuery string
	gotBody  string
	calls    int
}

func (s *judgmentStub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.calls++
		s.gotPath = r.Method + " " + r.URL.Path
		s.gotQuery = r.URL.RawQuery
		s.gotBody = string(raw)
		status, body := s.status, s.body
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func runJudgmentStub(t *testing.T, status int, body string, args ...string) (int, string, string, *judgmentStub) {
	t.Helper()
	stub := &judgmentStub{status: status, body: body}
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	full := append([]string{"policy", "request-judgment"}, args...)
	full = append(full, "--url", ts.URL, "--token", "tok")
	var out, errBuf bytes.Buffer
	code := Run(full, nil, &out, &errBuf)
	return code, out.String(), errBuf.String(), stub
}

const judgmentCreatedBody = `{
  "judgment_request": {"id": "JR-2", "action": "design", "status": "pending", "requester": "participant:worker",
    "summary": "draft a design", "requested_at": "2026-12-21T12:00:00Z"},
  "ticket": {"id": "PROJ-7", "display_id": "PROJ-7-bug-slug", "lifecycle_state": "triaging"}
}`

func TestCLIPolicyRequestJudgmentSuccess(t *testing.T) {
	code, out, errBuf, stub := runJudgmentStub(t, http.StatusCreated, judgmentCreatedBody,
		"PROJ-7", "--action", "design", "--summary", "draft a design", "--recommendation", "write it")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf)
	}
	if stub.gotPath != "POST /v1/tickets/PROJ-7/judgment-requests" {
		t.Errorf("path = %q", stub.gotPath)
	}
	var sent map[string]string
	if err := json.Unmarshal([]byte(stub.gotBody), &sent); err != nil {
		t.Fatalf("body: %v", err)
	}
	if sent["action"] != "design" || sent["summary"] != "draft a design" || sent["recommendation"] != "write it" {
		t.Errorf("sent body = %v", sent)
	}
	for _, want := range []string{"JR-2", "design", "PROJ-7", "/outbox"} {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q:\n%s", want, out)
		}
	}
}

func TestCLIPolicyRequestJudgmentJSONAndTicketFlag(t *testing.T) {
	code, out, errBuf, stub := runJudgmentStub(t, http.StatusCreated, judgmentCreatedBody,
		"--ticket", "PROJ-7", "--action", "build", "--summary", "s", "--json")
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%s", code, errBuf)
	}
	if stub.gotPath != "POST /v1/tickets/PROJ-7/judgment-requests" {
		t.Errorf("path = %q", stub.gotPath)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["judgment_request"] == nil {
		t.Errorf("json output = %s (err %v)", out, err)
	}
}

func TestCLIPolicyRequestJudgmentValidatesLocally(t *testing.T) {
	cases := map[string][]string{
		"no ticket":       {"--action", "build", "--summary", "s"},
		"two tickets":     {"A-1", "B-2", "--action", "build", "--summary", "s"},
		"bad action":      {"A-1", "--action", "approve", "--summary", "s"},
		"missing action":  {"A-1", "--summary", "s"},
		"blank summary":   {"A-1", "--action", "build", "--summary", "   "},
		"ticket conflict": {"A-1", "--ticket", "B-2", "--action", "build", "--summary", "s"},
	}
	for name, args := range cases {
		code, _, _, stub := runJudgmentStub(t, http.StatusCreated, judgmentCreatedBody, args...)
		if code == 0 {
			t.Errorf("%s: exit 0, want failure", name)
		}
		if stub.calls != 0 {
			t.Errorf("%s: made %d requests, want none", name, stub.calls)
		}
	}
}

func TestCLIPolicyRequestJudgmentRejectsOversizedLocally(t *testing.T) {
	big := strings.Repeat("x", model.MaxBodyBytes+1)
	cases := map[string][]string{
		"oversized summary":        {"A-1", "--action", "build", "--summary", big},
		"oversized recommendation": {"A-1", "--action", "build", "--summary", "s", "--recommendation", big},
	}
	for name, args := range cases {
		code, _, _, stub := runJudgmentStub(t, http.StatusCreated, judgmentCreatedBody, args...)
		if code == 0 {
			t.Errorf("%s: exit 0, want failure", name)
		}
		if stub.calls != 0 {
			t.Errorf("%s: made %d requests, want none", name, stub.calls)
		}
	}
}

func TestCLIPolicyRequestJudgmentAPIErrorsSurface(t *testing.T) {
	body := `{"code":"judgment_request_pending","error":"JR-1 build is already pending"}`
	code, _, errBuf, _ := runJudgmentStub(t, http.StatusConflict, body, "PROJ-7", "--action", "build", "--summary", "s")
	if code == 0 || !strings.Contains(errBuf, "JR-1") {
		t.Errorf("conflict exit=%d stderr=%s", code, errBuf)
	}
}

func TestCLIPolicyRequestJudgmentOlderHubSkew(t *testing.T) {
	code, _, errBuf, _ := runJudgmentStub(t, http.StatusNotFound, "404 page not found\n", "PROJ-7", "--action", "build", "--summary", "s")
	if code == 0 {
		t.Fatalf("skew exit = 0, want failure")
	}
	if !strings.Contains(errBuf, "version skew") || !strings.Contains(errBuf, "nothing was written") {
		t.Errorf("skew hint missing: %s", errBuf)
	}
}

func TestCLIPolicyExplainDesignApprovedFlag(t *testing.T) {
	stub := &judgmentStub{status: http.StatusOK, body: `{"principal":{"id":"h"},"action":"gate:design","resource":{},"decision":{"effect":"allow","allowed":true}}`}
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	var out, errBuf bytes.Buffer
	if code := Run([]string{"policy", "explain", "--action", "gate:design", "--project", "beta", "--design-approved", "--url", ts.URL, "--token", "tok"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(stub.gotQuery, "design_approved=true") {
		t.Errorf("query = %q, want design_approved=true", stub.gotQuery)
	}

	stub.gotQuery = ""
	out.Reset()
	if code := Run([]string{"policy", "explain", "--action", "gate:design", "--ticket", "PROJ-7", "--design-approved", "--url", ts.URL, "--token", "tok"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("ticket exit = %d", code)
	}
	if strings.Contains(stub.gotQuery, "design_approved") {
		t.Errorf("--ticket query must not assert design approval: %q", stub.gotQuery)
	}
}
