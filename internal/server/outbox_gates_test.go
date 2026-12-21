package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

func newOutboxGateTestServer(t *testing.T) (*hub.Hub, *Server, *httptest.Server) {
	t.Helper()
	return newOutboxGateTestServerPolicy(t, model.PolicyConfig{})
}

// newOutboxGateTestServerPolicy is newOutboxGateTestServer with an explicit policy configuration.
func newOutboxGateTestServerPolicy(t *testing.T, pol model.PolicyConfig) (*hub.Hub, *Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })

	h, err := hub.New(&config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Policy:   pol,
		Tokens:   []config.TokenEntry{{Name: "agent", Value: "agent-tok"}},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath, WebDist: spaFixture})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "proj",
		DisplayName: "Proj",
		IDPrefix:    "PROJ",
		Actor:       "human",
	}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	return h, srv, ts
}

func createGateTicket(t *testing.T, h *hub.Hub, key, kind, title, body, actor, lc string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:        "proj",
		Actor:          actor,
		Ref:            model.ExternalRef{Adapter: "github", Key: key, Kind: "issue", State: "open", URL: "https://github.com/" + strings.Replace(key, "#", "/issues/", 1)},
		Kind:           kind,
		Title:          title,
		Body:           body,
		Provenance:     "github:o/r",
		Trust:          model.TrustUntrusted,
		Sensitivity:    model.SensitivityPublic,
		SourceRef:      key,
		LifecycleState: lc,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket %s: %v", key, err)
	}
	return tk
}

func TestOutboxGatesHumanAuthEnforcement(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)

	tk := createGateTicket(t, h, "o/r#1", "bug", "External issue", "Details", "github:ext", string(lifecycle.StateQuarantined))
	prop, err := h.CreatePolicyProposal(hub.CreatePolicyProposalInput{
		Project:    "proj",
		Title:      "Trust alice",
		ProposedBy: "project:proj/agent",
	})
	if err != nil {
		t.Fatalf("CreatePolicyProposal: %v", err)
	}

	routes := []string{
		"/ui/outbox/tickets/" + tk.DisplayID() + "/admit",
		"/ui/outbox/tickets/" + tk.DisplayID() + "/decline",
		"/ui/outbox/tickets/" + tk.DisplayID() + "/approve-build",
		"/ui/outbox/tickets/" + tk.DisplayID() + "/decline-build",
		"/ui/outbox/tickets/" + tk.DisplayID() + "/skip",
		"/ui/outbox/proposals/" + prop.ID + "/approve",
		"/ui/outbox/proposals/" + prop.ID + "/reject",
	}

	for _, route := range routes {
		t.Run("unauth_"+route, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodPost, ts.URL+route, strings.NewReader(""))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Authorization", "Bearer agent-tok")
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("POST %s: %v", route, err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("POST %s status = %d, want 403", route, resp.StatusCode)
			}
			var errResp struct {
				Code string `json:"code"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&errResp); err != nil {
				t.Fatalf("decode error: %v", err)
			}
			if errResp.Code != "human_approval_required" {
				t.Fatalf("code = %q, want human_approval_required", errResp.Code)
			}
		})
	}

	// Cross-origin CSRF rejection even with valid human cookie.
	humanClient := mintHumanSessionClient(t, ts, srv)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/tickets/"+tk.DisplayID()+"/admit", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := humanClient.Do(req)
	if err != nil {
		t.Fatalf("CSRF POST: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF status = %d, want 403", resp.StatusCode)
	}
}

func TestOutboxGatesLifecycleEditableDraftsAndProposals(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)

	var closedIssues []string
	h.SetCommentPublisher(hub.PublishCommentFunc(func(_ context.Context, ref model.ExternalRef, body string) (hub.ExternalPublishResult, error) {
		return hub.ExternalPublishResult{
			ExternalID:  "999",
			ExternalURL: "https://github.com/o/r/issues/42#issuecomment-999",
		}, nil
	}))
	h.SetIssueCloser(hub.CloseIssueFunc(func(_ context.Context, repo string, issueNumber int) error {
		closedIssues = append(closedIssues, repo+"#"+string(rune('0'+issueNumber/10))+string(rune('0'+issueNumber%10)))
		return nil
	}))

	// 0. Unauthenticated /v1/ui/outbox returns an empty view with no human session.
	// The unlock banner and gate headings are template markup, owned by the React outbox tests.
	anonCode, anonBody := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/ui/outbox", "", "", "", nil)
	if anonCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/outbox (anonymous) = %d, want 200", anonCode)
	}
	var anonView web.OutboxData
	if err := json.Unmarshal(anonBody, &anonView); err != nil {
		t.Fatalf("decode anonymous /v1/ui/outbox: %v", err)
	}
	if anonView.HumanAuthenticated {
		t.Errorf("anonymous /v1/ui/outbox HumanAuthenticated = true, want false")
	}

	// Mint human session cookie; the view must now be authenticated.
	humanClient := mintHumanSessionClient(t, ts, srv)
	if view := getOutboxGateView(t, humanClient, ts); !view.HumanAuthenticated {
		t.Errorf("authenticated /v1/ui/outbox HumanAuthenticated = false, want true")
	}

	// 1. Gate 1: Quarantined tickets (admit + decline).
	q1 := createGateTicket(t, h, "o/r#10", "bug", "Quarantined bug", "Repro steps", "github:stranger", string(lifecycle.StateQuarantined))
	q2 := createGateTicket(t, h, "o/r#11", "feature", "Quarantined spam", "Spam", "github:spammer", string(lifecycle.StateQuarantined))

	// Gate 3: Awaiting build approval (approve-build + decline-build).
	b1 := createGateTicket(t, h, "o/r#20", "feature", "Feature needing build approval", "Spec", "github:user", string(lifecycle.StateAwaitingBuildApproval))
	b2 := createGateTicket(t, h, "o/r#21", "idea", "Idea to decline", "Out of scope", "github:user", string(lifecycle.StateAwaitingBuildApproval))

	// Gate 5/6: Outbox draft comment + editable draft + close_issue + skip outbox.
	ghTk := createGateTicket(t, h, "o/r#42", "bug", "Fix ready for outbox", "Bug", "github:user", string(lifecycle.StateAwaitingOutbox))
	_, draftComment, _, err := h.AddComment(ghTk.ID, hub.AddCommentInput{
		Actor:      "project:proj/agent",
		Body:       "Initial draft reply",
		Visibility: model.VisibilityPublic,
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	// Edit the draft comment via PATCH /v1/tickets/{id}/comments/{cid}.
	patchCode, patchBody := doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+ghTk.ID+"/comments/"+draftComment.ID, "agent-tok", "project:proj/agent", "", map[string]any{
		"body": "Refined draft reply",
	})
	if patchCode != http.StatusOK {
		t.Fatalf("PATCH comment = %d (%s), want 200", patchCode, string(patchBody))
	}
	var editedComment model.Comment
	if err := json.Unmarshal(patchBody, &editedComment); err != nil {
		t.Fatalf("unmarshal edited comment: %v", err)
	}
	if editedComment.Body != "Refined draft reply" || len(editedComment.EditHistory) != 1 || editedComment.EditHistory[0].Body != "Initial draft reply" {
		t.Fatalf("unexpected edited comment: %+v", editedComment)
	}

	// Ticket in awaiting_outbox with no pending comments (for Skip Outbox).
	skipTk := createGateTicket(t, h, "o/r#43", "bug", "Already handled externally", "Details", "github:user", string(lifecycle.StateAwaitingOutbox))

	// Policy Change Proposals via POST /v1/policy/proposals.
	propCode1, propBody1 := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/policy/proposals", "agent-tok", "project:proj/agent", "", map[string]any{
		"project":   "proj",
		"title":     "Add alice to trusted_authors",
		"rationale": "Frequent contributor",
		"changes":   map[string]any{"trusted_authors": []string{"alice"}},
	})
	if propCode1 != http.StatusCreated {
		t.Fatalf("POST /v1/policy/proposals = %d (%s), want 201", propCode1, string(propBody1))
	}
	var pp1 model.PolicyProposal
	_ = json.Unmarshal(propBody1, &pp1)

	propCode2, propBody2 := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/policy/proposals", "agent-tok", "project:proj/agent", "", map[string]any{
		"project":   "proj",
		"title":     "Disable human approval",
		"rationale": "Unsafe",
	})
	if propCode2 != http.StatusCreated {
		t.Fatalf("POST /v1/policy/proposals 2 = %d, want 201", propCode2)
	}
	var pp2 model.PolicyProposal
	_ = json.Unmarshal(propBody2, &pp2)

	// Verify GET /v1/ui/outbox carries every gate section, the draft with its edit history, and the proposals.
	view := getOutboxGateView(t, humanClient, ts)
	if len(view.QuarantinedItems) != 2 {
		t.Errorf("Gate 1 QuarantinedItems = %d, want 2", len(view.QuarantinedItems))
	}
	if len(view.BuildApprovalItems) != 2 {
		t.Errorf("Gate 3 BuildApprovalItems = %d, want 2", len(view.BuildApprovalItems))
	}
	var draft *web.OutboxItem
	for i := range view.Items {
		if view.Items[i].Ticket.ID == ghTk.ID && view.Items[i].Comment.ID == draftComment.ID {
			draft = &view.Items[i]
		}
	}
	if draft == nil {
		t.Fatalf("Gate 5/6 Items missing draft comment %s", draftComment.ID)
	}
	if draft.Comment.Body != "Refined draft reply" {
		t.Errorf("draft body = %q, want %q", draft.Comment.Body, "Refined draft reply")
	}
	if len(draft.Comment.EditHistory) != 1 || draft.Comment.EditHistory[0].Body != "Initial draft reply" {
		t.Errorf("draft EditHistory = %+v, want one prior revision %q", draft.Comment.EditHistory, "Initial draft reply")
	}
	if !draft.CanCloseIssue {
		t.Errorf("draft CanCloseIssue = false, want true (GitHub issue)")
	}
	if len(view.SkipOutboxItems) != 1 || view.SkipOutboxItems[0].Ticket.ID != skipTk.ID {
		t.Errorf("SkipOutboxItems = %+v, want only %s", view.SkipOutboxItems, skipTk.ID)
	}
	foundPP1 := false
	for _, p := range view.PolicyProposals {
		if p.Proposal.ID == pp1.ID && p.Proposal.Title == "Add alice to trusted_authors" {
			foundPP1 = true
		}
	}
	if !foundPP1 {
		t.Errorf("PolicyProposals missing %s %q", pp1.ID, "Add alice to trusted_authors")
	}

	// Execute Gate 1 admit & decline.
	postForm := func(path string, vals url.Values, wantCode int) {
		t.Helper()
		r, err := humanClient.PostForm(ts.URL+path, vals)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != wantCode {
			t.Fatalf("POST %s = %d, want %d", path, r.StatusCode, wantCode)
		}
	}

	postForm("/ui/outbox/tickets/"+q1.DisplayID()+"/admit", url.Values{}, http.StatusSeeOther)
	postForm("/ui/outbox/tickets/"+q1.DisplayID()+"/admit", url.Values{}, http.StatusConflict)
	postForm("/ui/outbox/tickets/"+q2.DisplayID()+"/decline", url.Values{}, http.StatusSeeOther)

	gotQ1, _, _ := h.GetTicket(q1.ID, "")
	if gotQ1.LifecycleState != string(lifecycle.StateTriaging) {
		t.Errorf("q1 lifecycle = %q, want triaging", gotQ1.LifecycleState)
	}
	gotQ2, _, _ := h.GetTicket(q2.ID, "")
	if gotQ2.LifecycleState != string(lifecycle.StateDeclined) || gotQ2.Status != "wontfix" {
		t.Errorf("q2 lifecycle/status = %q/%q, want declined/wontfix", gotQ2.LifecycleState, gotQ2.Status)
	}

	// Execute Gate 3 approve-build & decline-build.
	postForm("/ui/outbox/tickets/"+b1.DisplayID()+"/approve-build", url.Values{}, http.StatusSeeOther)
	postForm("/ui/outbox/tickets/"+b2.DisplayID()+"/decline-build", url.Values{}, http.StatusSeeOther)

	gotB1, _, _ := h.GetTicket(b1.ID, "")
	if gotB1.LifecycleState != string(lifecycle.StateBuilding) {
		t.Errorf("b1 lifecycle = %q, want building", gotB1.LifecycleState)
	}
	gotB2, _, _ := h.GetTicket(b2.ID, "")
	if gotB2.LifecycleState != string(lifecycle.StateDeclined) {
		t.Errorf("b2 lifecycle = %q, want declined", gotB2.LifecycleState)
	}

	// Execute Gate 5/6 approve + close_issue=1, and skip.
	postForm("/ui/outbox/"+ghTk.DisplayID()+"/"+draftComment.ID+"/approve", url.Values{"close_issue": {"1"}}, http.StatusSeeOther)
	if len(closedIssues) != 1 || closedIssues[0] != "o/r#42" {
		t.Fatalf("closedIssues = %v, want [o/r#42]", closedIssues)
	}
	gotGhTk, _, _ := h.GetTicket(ghTk.ID, "")
	if gotGhTk.LifecycleState != string(lifecycle.StateCleared) {
		t.Errorf("ghTk lifecycle = %q, want cleared", gotGhTk.LifecycleState)
	}

	postForm("/ui/outbox/tickets/"+skipTk.DisplayID()+"/skip", url.Values{}, http.StatusSeeOther)
	gotSkipTk, _, _ := h.GetTicket(skipTk.ID, "")
	if gotSkipTk.LifecycleState != string(lifecycle.StateCleared) {
		t.Errorf("skipTk lifecycle = %q, want cleared", gotSkipTk.LifecycleState)
	}

	// Execute Policy Proposal approve & reject.
	postForm("/ui/outbox/proposals/"+pp1.ID+"/approve", url.Values{}, http.StatusSeeOther)
	postForm("/ui/outbox/proposals/"+pp1.ID+"/approve", url.Values{}, http.StatusConflict)
	postForm("/ui/outbox/proposals/"+pp2.ID+"/reject", url.Values{}, http.StatusSeeOther)

	gotPP1, err := h.Store().GetPolicyProposal(pp1.ID)
	if err != nil || gotPP1.Status != model.PolicyProposalApproved {
		t.Errorf("pp1 = %+v err=%v, want approved", gotPP1, err)
	}
	gotPP2, err := h.Store().GetPolicyProposal(pp2.ID)
	if err != nil || gotPP2.Status != model.PolicyProposalRejected {
		t.Errorf("pp2 = %+v err=%v, want rejected", gotPP2, err)
	}
}

func TestOutboxDraftProposedCloseIssueAndOverride(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)

	var closedIssues []string
	h.SetCommentPublisher(hub.PublishCommentFunc(func(_ context.Context, ref model.ExternalRef, _ string) (hub.ExternalPublishResult, error) {
		return hub.ExternalPublishResult{ExternalID: "gh-1", ExternalURL: ref.URL + "#issuecomment-1"}, nil
	}))
	h.SetIssueCloser(hub.CloseIssueFunc(func(_ context.Context, repo string, issueNumber int) error {
		closedIssues = append(closedIssues, fmt.Sprintf("%s#%d", repo, issueNumber))
		return nil
	}))

	tkClose := createGateTicket(t, h, "o/r#101", "bug", "Issue #101", "body", "alice", string(lifecycle.StateAwaitingOutbox))
	tkOverride := createGateTicket(t, h, "o/r#102", "bug", "Issue #102", "body", "alice", string(lifecycle.StateAwaitingOutbox))
	tkReplyOnly := createGateTicket(t, h, "o/r#103", "bug", "Issue #103", "body", "alice", string(lifecycle.StateAwaitingOutbox))

	_, cClose, _, err := h.AddComment(tkClose.ID, hub.AddCommentInput{
		Body:       "Fixed, closing.",
		Visibility: model.VisibilityPublic,
		CloseIssue: true,
		Actor:      "project:proj/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, cOverride, _, err := h.AddComment(tkOverride.ID, hub.AddCommentInput{
		Body:       "Maybe fixed, closing?",
		Visibility: model.VisibilityPublic,
		CloseIssue: true,
		Actor:      "project:proj/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, cReplyOnly, _, err := h.AddComment(tkReplyOnly.ID, hub.AddCommentInput{
		Body:       "Need more info.",
		Visibility: model.VisibilityPublic,
		CloseIssue: false,
		Actor:      "project:proj/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	reqCode, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	reqCode.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	codeRespRaw, err := http.DefaultClient.Do(reqCode)
	if err != nil {
		t.Fatal(err)
	}
	var codeResp struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(codeRespRaw.Body).Decode(&codeResp)
	_ = codeRespRaw.Body.Close()

	jar, _ := cookiejar.New(nil)
	humanClient := &http.Client{Jar: jar}
	resp, err := humanClient.Get(ts.URL + codeResp.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	// The close-issue affordance is carried as CanCloseIssue on each draft item.
	view := getOutboxGateView(t, humanClient, ts)
	// Comment IDs are per-ticket (c1 on every ticket), so key by ticket and comment.
	proposedClose := map[string]bool{}
	for _, it := range view.Items {
		proposedClose[it.Ticket.ID+"/"+it.Comment.ID] = it.Comment.CloseIssue
		if !it.CanCloseIssue {
			t.Errorf("draft %s CanCloseIssue = false, want true (GitHub issue)", it.Comment.ID)
		}
		if it.ExternalKind != "Issue" {
			t.Errorf("draft %s ExternalKind = %q, want Issue", it.Comment.ID, it.ExternalKind)
		}
	}
	if !proposedClose[tkClose.ID+"/"+cClose.ID] || !proposedClose[tkOverride.ID+"/"+cOverride.ID] {
		t.Errorf("close-proposed drafts Comment.CloseIssue = %v, want true", proposedClose)
	}
	if v, ok := proposedClose[tkReplyOnly.ID+"/"+cReplyOnly.ID]; !ok {
		t.Errorf("reply-only draft %s/%s missing from Items", tkReplyOnly.ID, cReplyOnly.ID)
	} else if v {
		t.Errorf("reply-only draft Comment.CloseIssue = true, want false")
	}
	// The GitHub open state is carried on each outbox ticket, and on the ticket page before close.
	openItems := 0
	for _, it := range view.Items {
		if it.Ticket.ExternalRef != nil && it.Ticket.ExternalRef.State == "open" {
			openItems++
		}
	}
	if openItems != 3 {
		t.Errorf("outbox items with ExternalRef.State open = %d, want 3", openItems)
	}
	if tp := getUITicketPage(t, humanClient, ts, tkClose.DisplayID()); tp.Ticket.ExternalRef == nil || tp.Ticket.ExternalRef.State != "open" {
		t.Errorf("GET /v1/ui/tickets/%s ExternalRef.State before close, want open", tkClose.DisplayID())
	}
	if board := getUIBoard(t, humanClient, ts); !boardRowState(board, tkClose.ID, "open") {
		t.Errorf("GET /v1/ui/board row %s ExternalRef.State before close, want open", tkClose.ID)
	}

	postForm := func(path string, vals url.Values) {
		t.Helper()
		r, err := humanClient.PostForm(ts.URL+path, vals)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("POST %s final status = %d, want 200", path, r.StatusCode)
		}
	}

	// 1. One-click Approve on tkClose (no close_issue field): closes o/r#101.
	postForm("/ui/outbox/"+tkClose.DisplayID()+"/"+cClose.ID+"/approve", url.Values{})
	// 2. Edit & Post on tkOverride with close_issue_present=1 and close_issue unchecked: does NOT close o/r#102.
	postForm("/ui/outbox/"+tkOverride.DisplayID()+"/"+cOverride.ID+"/approve", url.Values{
		"body":                {"Keep open for verification."},
		"close_issue_present": {"1"},
	})
	// 3. One-click Approve on tkReplyOnly (close_issue=false): does NOT close o/r#103.
	postForm("/ui/outbox/"+tkReplyOnly.DisplayID()+"/"+cReplyOnly.ID+"/approve", url.Values{})

	if len(closedIssues) != 1 || closedIssues[0] != "o/r#101" {
		t.Fatalf("closedIssues = %v, want [o/r#101]", closedIssues)
	}
	if tp := getUITicketPage(t, humanClient, ts, tkClose.DisplayID()); tp.Ticket.ExternalRef == nil || tp.Ticket.ExternalRef.State != "closed" {
		t.Errorf("GET /v1/ui/tickets/%s after close ExternalRef.State, want closed", tkClose.DisplayID())
	}
	if board := getUIBoard(t, humanClient, ts); !boardRowState(board, tkClose.ID, "closed") {
		t.Errorf("GET /v1/ui/board row %s ExternalRef.State after close, want closed", tkClose.ID)
	}
}

// getUIBoard decodes the /v1/ui/board view model.
func getUIBoard(t *testing.T, client *http.Client, ts *httptest.Server) web.BoardData {
	t.Helper()
	resp, err := client.Get(ts.URL + "/v1/ui/board")
	if err != nil {
		t.Fatalf("GET /v1/ui/board: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/board = %d, want 200", resp.StatusCode)
	}
	var view web.BoardData
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatalf("decode /v1/ui/board: %v", err)
	}
	return view
}

// boardRowState reports whether the board row for ticket id carries the given external state.
func boardRowState(board web.BoardData, id, state string) bool {
	for _, row := range board.Tickets {
		if row.Ticket.ID == id {
			return row.Ticket.ExternalRef != nil && row.Ticket.ExternalRef.State == state
		}
	}
	return false
}

func TestOutboxGate1ExcludesTerminalTickets(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)

	openTk := createGateTicket(t, h, "o/r#200", "bug", "Active quarantined ticket", "Still open", "github:stranger", string(lifecycle.StateQuarantined))

	for _, tc := range []struct {
		key    string
		status string
		title  string
	}{
		{key: "o/r#201", status: "resolved", title: "Already resolved quarantined ticket"},
		{key: "o/r#202", status: "closed", title: "Already closed quarantined ticket"},
		{key: "o/r#203", status: "wontfix", title: "Already wontfix quarantined ticket"},
	} {
		tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
			Project:        "proj",
			Actor:          "github:stranger",
			Ref:            model.ExternalRef{Adapter: "github", Key: tc.key, Kind: "issue", State: "closed", URL: "https://github.com/" + strings.Replace(tc.key, "#", "/issues/", 1)},
			Kind:           "bug",
			Status:         tc.status,
			Title:          tc.title,
			Body:           "Details",
			Provenance:     "github:o/r",
			Trust:          model.TrustUntrusted,
			Sensitivity:    model.SensitivityPublic,
			SourceRef:      tc.key,
			LifecycleState: string(lifecycle.StateQuarantined),
		})
		if err != nil {
			t.Fatalf("UpsertExternalTicket %s (%s): %v", tc.key, tc.status, err)
		}
		if tk.Status != tc.status {
			t.Fatalf("%s status = %q, want %q", tc.key, tk.Status, tc.status)
		}
	}

	humanClient := mintHumanSessionClient(t, ts, srv)
	view := getOutboxGateView(t, humanClient, ts)

	if len(view.QuarantinedItems) != 1 {
		t.Fatalf("Gate 1 QuarantinedItems = %d, want 1", len(view.QuarantinedItems))
	}
	if got := view.QuarantinedItems[0]; got.DisplayID != openTk.DisplayID() || got.Ticket.ID != openTk.ID || got.Ticket.Title != "Active quarantined ticket" {
		t.Errorf("Gate 1 item = %s (id=%s) %q, want %s (id=%s) %q", got.DisplayID, got.Ticket.ID, got.Ticket.Title, openTk.DisplayID(), openTk.ID, "Active quarantined ticket")
	}
	for _, excluded := range []string{
		"Already resolved quarantined ticket",
		"Already closed quarantined ticket",
		"Already wontfix quarantined ticket",
	} {
		for _, q := range view.QuarantinedItems {
			if q.Ticket.Title == excluded {
				t.Errorf("unexpected terminal quarantined ticket %q in QuarantinedItems", excluded)
			}
		}
	}
}

// getOutboxGateView fetches GET /v1/ui/outbox with the given client and decodes the view model.
func getOutboxGateView(t *testing.T, client *http.Client, ts *httptest.Server) web.OutboxData {
	t.Helper()
	resp, err := client.Get(ts.URL + "/v1/ui/outbox")
	if err != nil {
		t.Fatalf("GET /v1/ui/outbox: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/outbox = %d, want 200", resp.StatusCode)
	}
	var view web.OutboxData
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatalf("decode /v1/ui/outbox: %v", err)
	}
	return view
}

// getUITicketPage fetches GET /v1/ui/tickets/{id} with the given client and decodes the page model.
func getUITicketPage(t *testing.T, client *http.Client, ts *httptest.Server, id string) web.TicketPageData {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/v1/ui/tickets/"+id, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/ui/tickets/%s: %v", id, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets/%s = %d, want 200", id, resp.StatusCode)
	}
	var page web.TicketPageData
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatalf("decode /v1/ui/tickets/%s: %v", id, err)
	}
	return page
}
