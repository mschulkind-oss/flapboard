package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const (
	revTestToken = "rev-test-admin-token"
	revActorA    = "project:alpha/agent"
	revActorB    = "project:beta/agent"
	revActorX    = "project:gamma/agent"
)

// revisionHub serves a real hub with projects alpha, beta and gamma, and returns its URL.
func revisionHub(t *testing.T) (string, *hub.Hub) {
	t.Helper()
	return revisionHubWrapped(t, nil)
}

// revisionHubWrapped is revisionHub with the real server handler optionally wrapped, so a test can
// stand in for an older hub that lacks the revision-bound routes.
func revisionHubWrapped(t *testing.T, wrap func(http.Handler) http.Handler) (string, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "beta", "gamma"},
		Tokens:        []config.TokenEntry{{Name: "admin", Value: revTestToken}},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	var handler http.Handler = srv.Handler()
	if wrap != nil {
		handler = wrap(handler)
	}
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts.URL, h
}

// revisionPost sends a JSON POST as actor and returns the status and decoded body.
func revisionPost(t *testing.T, base, path, actor string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+revTestToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Actor", actor)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// fileRevisionTicket files an open task on gamma's board, reported by reporter, and returns its ID.
func fileRevisionTicket(t *testing.T, base, reporter string) string {
	t.Helper()
	code, out := revisionPost(t, base, "/v1/tickets", reporter, map[string]any{"project": "gamma", "kind": "task", "title": "cli revision ticket"})
	if code != http.StatusCreated {
		t.Fatalf("file ticket status = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// fileRevisionRequest files an open request on gamma's board, reported by reporter, and returns its ID.
func fileRevisionRequest(t *testing.T, base, reporter string) string {
	t.Helper()
	return fileRevisionRequestOfType(t, base, reporter, "decision")
}

// fileRevisionRequestOfType is fileRevisionRequest for a request of the given type.
func fileRevisionRequestOfType(t *testing.T, base, reporter, typ string) string {
	t.Helper()
	code, out := revisionPost(t, base, "/v1/requests", reporter, map[string]any{
		"project": "gamma", "kind": "question", "title": "need a decision", "type": typ,
	})
	if code != http.StatusCreated {
		t.Fatalf("file request status = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// addRevisionWatcher makes alpha a watcher of the ticket, as gamma (the board owner).
func addRevisionWatcher(t *testing.T, base, id string) {
	t.Helper()
	if code, out := revisionPost(t, base, "/v1/tickets/"+id+"/watchers", revActorX, map[string]any{"watchers": []string{revActorA}}); code != http.StatusOK {
		t.Fatalf("add watcher = %d %v", code, out)
	}
}

// postBetaReply has B reply on the ticket with no --to, @alpha, or --reply-to, and returns the comment ID.
func postBetaReply(t *testing.T, base, id, body string) string {
	t.Helper()
	code, out := revisionPost(t, base, "/v1/tickets/"+id+"/comments", revActorB, map[string]any{"body": body})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("beta reply status = %d %v", code, out)
	}
	cid, _ := out["id"].(string)
	if cid == "" {
		t.Fatalf("beta reply has no id: %v", out)
	}
	return cid
}

// cliShowRevision runs show --json as A and returns the revision token from the read.
func cliShowRevision(t *testing.T, base, id string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{id, "--json", "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow --json: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &detail); err != nil {
		t.Fatalf("decode show --json: %v", err)
	}
	rev, _ := detail["revision"].(string)
	if rev == "" {
		t.Fatalf("show --json has no revision: %s", stdout.String())
	}
	return rev
}

// cliAckRevision runs ack --revision as A.
func cliAckRevision(t *testing.T, base, id, rev string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := cmdAck([]string{id, "--revision", rev, "--url", base, "--token", revTestToken, "--as", revActorA}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdAck --revision: %v", err)
	}
}

// cliCommentRevision runs comment --revision as A with a plain reply body.
func cliCommentRevision(t *testing.T, base, id, rev string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := cmdComment([]string{id, "--body", "my reply", "--revision", rev, "--url", base, "--token", revTestToken, "--as", revActorA}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("cmdComment --revision: %v", err)
	}
	if !strings.Contains(stdout.String(), "revision-bound") {
		t.Fatalf("comment output = %q, want revision-bound confirmation", stdout.String())
	}
}

// cliRespondRevision runs comment --revision --response outcome --respondent human:owner as A.
func cliRespondRevision(t *testing.T, base, id, rev, outcome string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := cmdComment([]string{id, "--body", outcome, "--revision", rev, "--response", outcome, "--respondent", "human:owner",
		"--url", base, "--token", revTestToken, "--as", revActorA}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("cmdComment --revision --response: %v", err)
	}
}

// cliAttentionItem runs attention --for project --json and returns the item for ticket id, or nil.
func cliAttentionItem(t *testing.T, base, project, id string) map[string]any {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if err := cmdAttention([]string{"--for", project, "--json", "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdAttention --json: %v", err)
	}
	var resp struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("decode attention --json: %v\n%s", err, stdout.String())
	}
	for _, it := range resp.Items {
		if it["ticket_id"] == id {
			return it
		}
	}
	return nil
}

// requireUnansweredReply checks A's queue lists the ticket with reason unanswered_reply, naming replyID.
func requireUnansweredReply(t *testing.T, base, id, replyID string) {
	t.Helper()
	it := cliAttentionItem(t, base, "alpha", id)
	if it == nil {
		t.Fatalf("ticket %s is not in alpha's queue; B's reply %s was hidden", id, replyID)
	}
	if it["reason"] != "unanswered_reply" || it["latest_comment_id"] != replyID {
		t.Fatalf("attention item = %v, want unanswered_reply naming %s", it, replyID)
	}
}

// ticketCommentCount returns how many comments the hub holds on the ticket.
func ticketCommentCount(t *testing.T, h *hub.Hub, id string) int {
	t.Helper()
	_, comments, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	return len(comments)
}

// TestShowPrintsRevisionLine checks show prints a Revision line and a JSON revision key when the
// hub supplies a revision.
func TestShowPrintsRevisionLine(t *testing.T) {
	base, _ := revisionHub(t)
	id := fileRevisionTicket(t, base, revActorX)

	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{id, "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow: %v", err)
	}
	if !strings.Contains(stdout.String(), "Revision: "+id+"~") {
		t.Fatalf("show output has no Revision line:\n%s", stdout.String())
	}

	stdout.Reset()
	if err := cmdShow([]string{id, "--json", "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow --json: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &detail); err != nil {
		t.Fatalf("decode show --json: %v", err)
	}
	if rev, _ := detail["revision"].(string); !strings.HasPrefix(rev, id+"~") {
		t.Fatalf("show --json revision = %v, want a token for %s", detail["revision"], id)
	}
}

// TestShowOmitsRevisionLineWhenAbsent checks show prints no Revision line and no JSON revision key
// when the hub's detail carries no revision, as from an older hub.
func TestShowOmitsRevisionLineWhenAbsent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ALPHA-1","project":"alpha","title":"old hub","status":"open"}`))
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{"ALPHA-1", "--url", ts.URL, "--token", "t"}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow: %v", err)
	}
	if strings.Contains(stdout.String(), "Revision:") {
		t.Fatalf("show printed a Revision line without a revision:\n%s", stdout.String())
	}
	stdout.Reset()
	if err := cmdShow([]string{"ALPHA-1", "--json", "--url", ts.URL, "--token", "t"}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow --json: %v", err)
	}
	if strings.Contains(stdout.String(), `"revision"`) {
		t.Fatalf("show --json has a revision key without a revision:\n%s", stdout.String())
	}
}

// sameSecondVariants runs fn for the filer variant (A reads in the filing second) and the watcher
// variant (A watches a ticket gamma filed). The reads and replies run back to back on the wall
// clock, as the server-level rule-4 tests do, so B's reply lands in the same second in practice.
func sameSecondVariants(t *testing.T, fn func(t *testing.T, base string, id string)) {
	t.Helper()
	for _, variant := range []string{"filer", "watcher"} {
		t.Run(variant, func(t *testing.T) {
			base, _ := revisionHub(t)
			var id string
			if variant == "filer" {
				id = fileRevisionTicket(t, base, revActorA)
			} else {
				id = fileRevisionTicket(t, base, revActorX)
				addRevisionWatcher(t, base, id)
			}
			fn(t, base, id)
		})
	}
}

// TestAckRevisionSameSecondReplyVisible is the CLI rule-4 regression for ack --revision: A reads
// with show --json, B replies in the same second, A acknowledges with its read token, and B's reply
// must still be listed for A.
func TestAckRevisionSameSecondReplyVisible(t *testing.T) {
	sameSecondVariants(t, func(t *testing.T, base string, id string) {
		rev := cliShowRevision(t, base, id)
		replyID := postBetaReply(t, base, id, "reply from beta, no mention")
		cliAckRevision(t, base, id, rev)
		requireUnansweredReply(t, base, id, replyID)
	})
}

// TestCommentRevisionSameSecondReplyVisible runs the CLI path of the rule-4 fixture: A reads with
// show --json, B replies as project:beta/agent in the same second, A's comment --revision succeeds,
// and B's reply (not A's comment) is the latest listed for A.
func TestCommentRevisionSameSecondReplyVisible(t *testing.T) {
	sameSecondVariants(t, func(t *testing.T, base string, id string) {
		rev := cliShowRevision(t, base, id)
		replyID := postBetaReply(t, base, id, "reply from beta, no mention")
		cliCommentRevision(t, base, id, rev)
		requireUnansweredReply(t, base, id, replyID)
	})
}

// TestRespondRevisionSameSecondReplyVisible is the CLI rule-4 regression for a response: on a
// request, A's comment --revision --response answered --respondent human:owner must not hide B's
// same-second reply.
func TestRespondRevisionSameSecondReplyVisible(t *testing.T) {
	for _, variant := range []string{"filer", "watcher"} {
		t.Run(variant, func(t *testing.T) {
			base, _ := revisionHub(t)
			// changes_requested keeps the request open, so the ticket stays in A's queue; a
			// fulfilling outcome would resolve it and legitimately remove it from the queue.
			var id string
			if variant == "filer" {
				id = fileRevisionRequestOfType(t, base, revActorA, "approval")
			} else {
				id = fileRevisionRequestOfType(t, base, revActorX, "approval")
				addRevisionWatcher(t, base, id)
			}
			rev := cliShowRevision(t, base, id)
			replyID := postBetaReply(t, base, id, "reply from beta, no mention")
			cliRespondRevision(t, base, id, rev, "changes_requested")
			requireUnansweredReply(t, base, id, replyID)
		})
	}
}

// TestAckRevisionNoInterveningClears checks that when nothing changed between A's read and its
// acknowledgment, the ticket leaves A's queue: first with a plain reply present at the read, then
// with an external comment present at the read whose supplied created_at is later than updated_at.
func TestAckRevisionNoInterveningClears(t *testing.T) {
	t.Run("reply", func(t *testing.T) {
		base, _ := revisionHub(t)
		id := fileRevisionTicket(t, base, revActorA)
		postBetaReply(t, base, id, "reply before the read")
		rev := cliShowRevision(t, base, id)
		cliAckRevision(t, base, id, rev)
		if it := cliAttentionItem(t, base, "alpha", id); it != nil {
			t.Fatalf("ticket still in alpha's queue after an acknowledgment with nothing new: %v", it)
		}
	})
	t.Run("external", func(t *testing.T) {
		base, h := revisionHub(t)
		id := fileRevisionTicket(t, base, revActorA)
		if _, _, err := h.ImportExternalComment(id, hub.ExternalCommentInput{
			Actor: revActorX, Author: "github:outsider", Body: "external note", ExternalID: "ext-1",
			Provenance: "github:outsider", CreatedAt: time.Now().UTC().Add(time.Hour),
		}); err != nil {
			t.Fatalf("ImportExternalComment: %v", err)
		}
		rev := cliShowRevision(t, base, id)
		cliAckRevision(t, base, id, rev)
		if it := cliAttentionItem(t, base, "alpha", id); it != nil {
			t.Fatalf("ticket still in alpha's queue after an acknowledgment with nothing new: %v", it)
		}
	})
}

// TestRevisionLessCLIRegression checks that ack and comment without --revision still succeed against
// the real hub. A revision-less action also deletes the project's seen_comments entry, as today.
func TestRevisionLessCLIRegression(t *testing.T) {
	t.Run("ack", func(t *testing.T) {
		base, _ := revisionHub(t)
		id := fileRevisionTicket(t, base, revActorA)
		postBetaReply(t, base, id, "reply before the ack")
		var stdout, stderr bytes.Buffer
		if err := cmdAck([]string{id, "--url", base, "--token", revTestToken, "--as", revActorA}, &stdout, &stderr); err != nil {
			t.Fatalf("revision-less cmdAck: %v", err)
		}
		if !strings.Contains(stdout.String(), "acknowledged") {
			t.Fatalf("ack output = %q, want acknowledged", stdout.String())
		}
		if it := cliAttentionItem(t, base, "alpha", id); it != nil {
			t.Fatalf("ticket still in alpha's queue after a revision-less ack: %v", it)
		}
	})
	t.Run("comment", func(t *testing.T) {
		base, h := revisionHub(t)
		id := fileRevisionTicket(t, base, revActorA)
		rev := cliShowRevision(t, base, id)
		cliCommentRevision(t, base, id, rev)
		tk, _, err := h.GetTicket(id, "")
		if err != nil {
			t.Fatalf("GetTicket: %v", err)
		}
		if _, ok := tk.SeenComments["alpha"]; !ok {
			t.Fatalf("revision-bound comment did not set seen_comments[alpha]: %v", tk.SeenComments)
		}
		before := ticketCommentCount(t, h, id)
		var stdout, stderr bytes.Buffer
		if err := cmdComment([]string{id, "--body", "plain reply", "--url", base, "--token", revTestToken, "--as", revActorA}, nil, &stdout, &stderr); err != nil {
			t.Fatalf("revision-less cmdComment: %v", err)
		}
		if got := ticketCommentCount(t, h, id); got != before+1 {
			t.Fatalf("comment count = %d, want %d", got, before+1)
		}
		tk, _, err = h.GetTicket(id, "")
		if err != nil {
			t.Fatalf("GetTicket: %v", err)
		}
		if _, ok := tk.SeenComments["alpha"]; ok {
			t.Fatalf("revision-less comment left seen_comments[alpha] = %v", tk.SeenComments)
		}
	})
}

// TestRevisionSkewCLIErrorsLeaveTicketUnchanged runs the three revision-bound CLI commands against a
// hub whose revision routes answer with a plain 404, as an older hub does. Each must fail with the
// version-skew error and leave the ticket with no acked_by entry and no new comment.
func TestRevisionSkewCLIErrorsLeaveTicketUnchanged(t *testing.T) {
	skewOnRevisionRoutes := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Path
			if strings.HasSuffix(p, "/ack-revision") || strings.HasSuffix(p, "/comment-revision") || strings.HasSuffix(p, "/response-revision") {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	base, h := revisionHubWrapped(t, skewOnRevisionRoutes)
	id := fileRevisionRequest(t, base, revActorA)
	postBetaReply(t, base, id, "reply before the read")
	rev := cliShowRevision(t, base, id)
	before := ticketCommentCount(t, h, id)

	var stdout, stderr bytes.Buffer
	err := cmdAck([]string{id, "--revision", rev, "--url", base, "--token", revTestToken, "--as", revActorA}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdAck --revision err = %v, want version-skew error", err)
	}
	tk, _, gerr := h.GetTicket(id, "")
	if gerr != nil {
		t.Fatalf("GetTicket: %v", gerr)
	}
	if _, ok := tk.AckedBy["alpha"]; ok {
		t.Fatalf("skewed ack-revision wrote acked_by: %v", tk.AckedBy)
	}

	stdout.Reset()
	stderr.Reset()
	err = cmdComment([]string{id, "--body", "my reply", "--revision", rev, "--url", base, "--token", revTestToken, "--as", revActorA}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdComment --revision err = %v, want version-skew error", err)
	}
	if got := ticketCommentCount(t, h, id); got != before {
		t.Fatalf("skewed comment-revision changed comment count %d -> %d", before, got)
	}

	stdout.Reset()
	stderr.Reset()
	err = cmdComment([]string{id, "--body", "answered", "--revision", rev, "--response", "answered", "--respondent", "human:owner",
		"--url", base, "--token", revTestToken, "--as", revActorA}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdComment --revision --response err = %v, want version-skew error", err)
	}
	if got := ticketCommentCount(t, h, id); got != before {
		t.Fatalf("skewed response-revision changed comment count %d -> %d", before, got)
	}
	tk, _, gerr = h.GetTicket(id, "")
	if gerr != nil {
		t.Fatalf("GetTicket: %v", gerr)
	}
	if _, ok := tk.AckedBy["alpha"]; ok {
		t.Fatalf("skewed revision calls wrote acked_by: %v", tk.AckedBy)
	}
}
