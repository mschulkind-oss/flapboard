package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// trustStub is a minimal hub stand-in for the three dedicated trust routes.
type trustStub struct {
	mu       sync.Mutex
	status   int
	body     string
	requests []string
	bodies   []string
}

func (s *trustStub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
		s.bodies = append(s.bodies, string(raw))
		status, body := s.status, s.body
		s.mu.Unlock()
		if status == http.StatusNotFound && body == "" {
			// An older hub's bare route miss: plain text, no JSON error envelope.
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func runTrustStub(t *testing.T, status int, body string, args ...string) (int, string, string, *trustStub) {
	t.Helper()
	stub := &trustStub{status: status, body: body}
	ts := httptest.NewServer(stub.handler())
	t.Cleanup(ts.Close)
	full := append([]string{"trust"}, args...)
	full = append(full, "--url", ts.URL, "--token", "tok")
	var out, errBuf bytes.Buffer
	code := Run(full, nil, &out, &errBuf)
	return code, out.String(), errBuf.String(), stub
}

const trustChangeOKBody = `{
  "ticket": {"id": "PROJ-7", "display_id": "PROJ-7-slug", "trust": "peer"},
  "trust_change": {"id": "01JXYZ", "ticket_id": "PROJ-7", "target_kind": "ticket", "old_trust": "",
    "new_trust": "peer", "actor_kind": "agent", "actor": "token:tok", "reason": "maintainer confirmed",
    "changed_at": "2026-12-21T14:05:12Z"}
}`

const trustHistoryBody = `{"ticket_id": "PROJ-7", "entries": [
  {"id": "01A", "ticket_id": "PROJ-7", "target_kind": "ticket", "old_trust": "", "new_trust": "peer",
   "actor_kind": "human", "actor": "human:cookie", "source_ref": "mschulkind-oss/flapboard#42",
   "reason": "first look", "changed_at": "2026-12-21T14:00:00Z"},
  {"id": "01B", "ticket_id": "PROJ-7", "target_kind": "comment", "comment_id": "c3", "old_trust": "untrusted",
   "new_trust": "trusted", "actor_kind": "rule", "actor": "rule:dependabot-trusted", "rule_id": "dependabot-trusted",
   "reason": "bot match", "changed_at": "2026-12-21T15:00:00Z"}
]}`

func TestCLITrustSetRoutesAndSendsOnlyTrustAndReason(t *testing.T) {
	code, out, errBuf, stub := runTrustStub(t, http.StatusOK, trustChangeOKBody,
		"set", "PROJ-7", "--trust", " Peer ", "--reason", "  maintainer confirmed  ")
	if code != 0 {
		t.Fatalf("ticket set exit=%d stderr=%s", code, errBuf)
	}
	if got := stub.requests[0]; got != "POST /v1/tickets/PROJ-7/trust" {
		t.Errorf("route = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(stub.bodies[0]), &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if len(body) != 2 || body["trust"] != "peer" || body["reason"] != "maintainer confirmed" {
		t.Errorf("body = %v, want exactly {trust, reason}", body)
	}
	if !strings.Contains(out, "PROJ-7: (unset) -> peer") {
		t.Errorf("text output = %q", out)
	}

	code, out, errBuf, stub = runTrustStub(t, http.StatusOK, trustChangeOKBody,
		"set", "PROJ-7", "--comment", "C3", "--trust", "untrusted", "--reason", "spam", "--json")
	if code != 0 {
		t.Fatalf("comment set exit=%d stderr=%s", code, errBuf)
	}
	if got := stub.requests[0]; got != "POST /v1/tickets/PROJ-7/comments/c3/trust" {
		t.Errorf("comment route = %q", got)
	}
	var js map[string]any
	if err := json.Unmarshal([]byte(out), &js); err != nil || js["trust_change"] == nil {
		t.Errorf("--json output is not the API response: %v %s", err, out)
	}
}

func TestCLITrustSetValidatesBeforeAnyRequest(t *testing.T) {
	cases := map[string][]string{
		"missing trust":      {"set", "PROJ-7", "--reason", "why"},
		"invalid trust":      {"set", "PROJ-7", "--trust", "admin", "--reason", "why"},
		"missing reason":     {"set", "PROJ-7", "--trust", "peer"},
		"blank reason":       {"set", "PROJ-7", "--trust", "peer", "--reason", "   "},
		"bad comment id":     {"set", "PROJ-7", "--comment", "x9", "--trust", "peer", "--reason", "why"},
		"no ticket":          {"set", "--trust", "peer", "--reason", "why"},
		"history no ticket":  {"history"},
		"history bad cid":    {"history", "PROJ-7", "--comment", "bogus"},
		"unknown subcommand": {"frobnicate"},
	}
	for name, args := range cases {
		code, _, _, stub := runTrustStub(t, http.StatusOK, trustChangeOKBody, args...)
		if code == 0 {
			t.Errorf("%s: exit 0, want failure", name)
		}
		if len(stub.requests) != 0 {
			t.Errorf("%s: sent %v, want no request", name, stub.requests)
		}
	}
}

func TestCLITrustHistoryTextJSONAndEmpty(t *testing.T) {
	code, out, errBuf, stub := runTrustStub(t, http.StatusOK, trustHistoryBody, "history", "PROJ-7")
	if code != 0 {
		t.Fatalf("history exit=%d stderr=%s", code, errBuf)
	}
	if stub.requests[0] != "GET /v1/tickets/PROJ-7/trust-history" {
		t.Errorf("route = %q", stub.requests[0])
	}
	for _, want := range []string{
		"2026-12-21T14:00:00Z", "ticket", "(unset) -> peer", "human:cookie", "mschulkind-oss/flapboard#42", "first look",
		"comment c3", "untrusted -> trusted", "rule:dependabot-trusted", "bot match",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "14:00:00") > strings.Index(out, "15:00:00") {
		t.Errorf("history not chronological:\n%s", out)
	}

	code, out, _, stub = runTrustStub(t, http.StatusOK, trustHistoryBody, "history", "PROJ-7", "--comment", "c3", "--json")
	if code != 0 || stub.requests[0] != "GET /v1/tickets/PROJ-7/trust-history?comment=c3" {
		t.Fatalf("comment history code=%d route=%q", code, stub.requests)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || got["entries"] == nil {
		t.Errorf("--json must print the API response: %v %s", err, out)
	}

	empty := `{"ticket_id": "PROJ-7", "entries": []}`
	code, out, _, _ = runTrustStub(t, http.StatusOK, empty, "history", "PROJ-7")
	if code != 0 || !strings.Contains(out, "no trust changes recorded for PROJ-7") {
		t.Errorf("empty state code=%d out=%q", code, out)
	}
}

func TestCLITrustOldHubSkewWritesNothingAndNeverFallsBack(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"set ticket", []string{"set", "PROJ-7", "--trust", "peer", "--reason", "why"}, "POST /v1/tickets/PROJ-7/trust"},
		{"set comment", []string{"set", "PROJ-7", "--comment", "c2", "--trust", "peer", "--reason", "why"}, "POST /v1/tickets/PROJ-7/comments/c2/trust"},
		{"history ticket", []string{"history", "PROJ-7"}, "GET /v1/tickets/PROJ-7/trust-history"},
		{"history comment", []string{"history", "PROJ-7", "--comment", "c2"}, "GET /v1/tickets/PROJ-7/trust-history"},
	}
	for _, tc := range cases {
		code, _, errBuf, stub := runTrustStub(t, http.StatusNotFound, "", tc.args...)
		if code == 0 {
			t.Fatalf("%s: exit 0 on old-hub 404", tc.name)
		}
		if !strings.Contains(errBuf, "nothing was written") || !strings.Contains(errBuf, "version skew") {
			t.Errorf("%s: stderr = %q, want skew message", tc.name, errBuf)
		}
		if len(stub.requests) != 1 {
			t.Fatalf("%s: requests = %v, want exactly the dedicated route", tc.name, stub.requests)
		}
		if !strings.HasPrefix(stub.requests[0], tc.want) {
			t.Errorf("%s: route = %q, want prefix %q", tc.name, stub.requests[0], tc.want)
		}
	}
}

func TestCLITrustRegisteredInDispatchHelpAndRegistry(t *testing.T) {
	found := false
	for _, c := range commandRegistry {
		if c.Name == "trust" {
			found = true
		}
	}
	if !found {
		t.Fatal("trust missing from commandRegistry")
	}
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"help"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("help rc=%d", rc)
	}
	if !strings.Contains(stdout.String(), "  trust ") {
		t.Fatalf("root help missing trust:\n%s", stdout.String())
	}
}

// trustE2EAgentToken may change trust (trust_changer: true); trustE2EPlainToken may not.
const (
	trustE2EAgentToken = "trust-e2e-agent-token"
	trustE2EPlainToken = "trust-e2e-plain-token"
)

// startTrustHub serves the real hub and HTTP server over storeDir and dbPath.
func startTrustHub(t *testing.T, storeDir, dbPath string) (*hub.Hub, *server.Server, string) {
	t.Helper()
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "beta"},
		Tokens: []config.TokenEntry{
			{Name: "agent", Value: trustE2EAgentToken, TrustChanger: true},
			{Name: "plain", Value: trustE2EPlainToken},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = srv.Close()
		_ = h.Close()
	})
	return h, srv, ts.URL
}

// trustE2EPost sends a JSON POST with the given bearer token and optional X-Actor.
func trustE2EPost(t *testing.T, base, token, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Actor", "project:alpha/agent")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// trustE2EHistory reads a ticket's history through the CLI, as raw JSON entries.
func trustE2EHistory(t *testing.T, base, id string, extra ...string) []model.TrustChange {
	t.Helper()
	args := append([]string{"trust", "history", id, "--json", "--url", base, "--token", trustE2EAgentToken}, extra...)
	var out, errBuf bytes.Buffer
	if code := Run(args, nil, &out, &errBuf); code != 0 {
		t.Fatalf("trust history %v: exit %d: %s", args, code, errBuf.String())
	}
	var resp struct {
		TicketID string              `json:"ticket_id"`
		Entries  []model.TrustChange `json:"entries"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("history json: %v\n%s", err, out.String())
	}
	return resp.Entries
}

func trustE2ECLI(t *testing.T, base, token string, args ...string) (int, string) {
	t.Helper()
	full := append([]string{"trust"}, args...)
	full = append(full, "--url", base, "--token", token)
	var out, errBuf bytes.Buffer
	code := Run(full, nil, &out, &errBuf)
	return code, errBuf.String()
}

func TestTrustCLIEndToEndRoundTripSurvivesMoveAndReindex(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	h, _, base := startTrustHub(t, storeDir, dbPath)
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	code, created := trustE2EPost(t, base, trustE2EAgentToken, "/v1/tickets",
		map[string]any{"project": "alpha", "kind": "task", "title": "trust round trip"})
	if code != http.StatusCreated {
		t.Fatalf("file ticket: %d %v", code, created)
	}
	id, _ := created["id"].(string)

	// An ordinary token is refused; nothing is written.
	if code, stderr := trustE2ECLI(t, base, trustE2EPlainToken, "set", id, "--trust", "peer", "--reason", "sneak"); code == 0 {
		t.Fatalf("plain token trust set succeeded: %s", stderr)
	}
	if got := trustE2EHistory(t, base, id); len(got) != 0 {
		t.Fatalf("refused change left history: %+v", got)
	}

	// Ticket: effective default -> trusted -> untrusted, through the CLI.
	_, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatal(err)
	}
	defaultTrust := ticketTrustFor(t, h, id)
	for _, args := range [][]string{
		{"set", id, "--trust", "trusted", "--reason", "maintainer confirmed"},
		{"set", id, "--trust", "untrusted", "--reason", "second look"},
	} {
		if code, stderr := trustE2ECLI(t, base, trustE2EAgentToken, args...); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, stderr)
		}
	}
	// Comment: a reply, then its trust set through the CLI comment route.
	code, reply := trustE2EPost(t, base, trustE2EAgentToken, "/v1/tickets/"+id+"/comments",
		map[string]any{"body": "reporter thread"})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("comment: %d %v", code, reply)
	}
	cid, _ := reply["id"].(string)
	if code, stderr := trustE2ECLI(t, base, trustE2EAgentToken, "set", id, "--comment", cid, "--trust", "untrusted", "--reason", "spam check"); code != 0 {
		t.Fatalf("comment set: %s", stderr)
	}
	// Named rule actor, recorded through the hub-internal seam.
	if _, _, err := h.ApplyTicketTrustRule(id, "dependabot-trusted", "trusted", "bot match"); err != nil {
		t.Fatal(err)
	}

	// Attribution cannot be spoofed by request body fields.
	code, spoof := trustE2EPost(t, base, trustE2EAgentToken, "/v1/tickets/"+id+"/trust",
		map[string]any{"trust": "peer", "reason": "spoof attempt", "actor_kind": "human", "actor": "human:cookie", "source_ref": "evil#1"})
	if code != http.StatusOK {
		t.Fatalf("spoof request: %d %v", code, spoof)
	}

	// Move to another project, which reassigns the ID while the history keeps the recorded ID.
	code, moved := trustE2EPost(t, base, trustE2EAgentToken, "/v1/tickets/"+id+"/move", map[string]any{"project": "beta"})
	if code != http.StatusOK {
		t.Fatalf("move: %d %v", code, moved)
	}
	movedTicket, _ := moved["ticket"].(map[string]any)
	newID, _ := movedTicket["id"].(string)
	if newID == "" || newID == id {
		t.Fatalf("move did not reassign the ID: %v", moved)
	}

	before := trustE2EHistory(t, base, newID)
	if len(before) != 5 {
		t.Fatalf("history entries = %d, want 5: %+v", len(before), before)
	}
	if before[0].OldTrust != defaultTrust {
		t.Fatalf("first change old_trust = %q, want effective default %q", before[0].OldTrust, defaultTrust)
	}
	for _, e := range before {
		if e.TicketID != id {
			t.Errorf("recorded ticket_id = %q, want original %q", e.TicketID, id)
		}
		if e.ActorKind == model.TrustActorHuman {
			t.Errorf("spoofed actor_kind accepted: %+v", e)
		}
	}
	beforeCommentTrust := commentTrustFor(t, h, newID, cid)
	beforeTicketTrust := ticketTrustFor(t, h, newID)

	// Delete the ephemeral index, reopen the same canonical store, and reindex.
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}
	h2, _, base2 := startTrustHub(t, storeDir, dbPath)
	if _, _, err := h2.Reindex(); err != nil {
		t.Fatal(err)
	}
	after := trustE2EHistory(t, base2, newID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("history changed across delete+reindex:\nbefore=%+v\nafter=%+v", before, after)
	}
	if got := ticketTrustFor(t, h2, newID); got != beforeTicketTrust || got != "peer" {
		t.Fatalf("ticket trust after reindex = %q, want peer (spoofed change applied)", got)
	}
	if got := commentTrustFor(t, h2, newID, cid); got != beforeCommentTrust || got != "untrusted" {
		t.Fatalf("comment trust after reindex = %q, want %q", got, beforeCommentTrust)
	}
	// The comment-scoped history keeps only that comment's change.
	commentHist := trustE2EHistory(t, base2, newID, "--comment", cid)
	if len(commentHist) != 1 || commentHist[0].CommentID != cid {
		t.Fatalf("comment history after reindex = %+v", commentHist)
	}
}

func ticketTrustFor(t *testing.T, h *hub.Hub, id string) string {
	t.Helper()
	tk, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatal(err)
	}
	return tk.EffectiveTrust()
}

func commentTrustFor(t *testing.T, h *hub.Hub, id, cid string) string {
	t.Helper()
	_, comments, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range comments {
		if c.ID == cid {
			return c.EffectiveTrust()
		}
	}
	t.Fatalf("comment %s not found on %s", cid, id)
	return ""
}
