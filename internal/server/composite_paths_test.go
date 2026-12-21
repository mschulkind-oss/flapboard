package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
)

// The composite route accepts every body and comment the two routes it replaces
// accept on their own: each keeps its own single-request limit.
func TestTicketChangesAcceptsBodyAndCommentAtSeparateLimits(t *testing.T) {
	t.Parallel()
	base, token, h, id := compositeFixture(t)
	body := strings.Repeat("b", 160*1024)
	comment := strings.Repeat("c", 160*1024)

	// Each half fits its own route today.
	if code, out := doReq(t, http.DefaultClient, http.MethodPatch, base+"/v1/tickets/"+id, token, "proj/agent", "", map[string]any{"body": body}); code != http.StatusOK {
		t.Fatalf("PATCH 160 KiB body: %d %s", code, out)
	}
	if code, out := doReq(t, http.DefaultClient, http.MethodPost, base+"/v1/tickets/"+id+"/comments", token, "proj/agent", "", map[string]any{"body": comment}); code != http.StatusCreated {
		t.Fatalf("POST 160 KiB comment: %d %s", code, out)
	}

	code, out := doReq(t, http.DefaultClient, http.MethodPost, base+"/v1/tickets/"+id+"/changes", token, "proj/agent", "",
		map[string]any{"body": body + "2", "status": "in_progress", "comment": comment + "2"})
	if code != http.StatusOK {
		t.Fatalf("composite with 160 KiB body and 160 KiB comment: %d %.200s", code, out)
	}
	got, comments, _ := h.GetTicket(id, "")
	if got.Body != body+"2" || len(comments) != 2 || comments[1].Body != comment+"2" {
		t.Fatalf("composite did not write both halves: body %d bytes, %d comments", len(got.Body), len(comments))
	}
}

// A caller allowed to comment but not update gets the comment posted and
// published untagged, and PATCH's policy refusal for the update.
func TestTicketChangesPolicyRefusalAfterCommentCommits(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	code, id := fileAlpha(t, ts, "tok-rep", "")
	if code != http.StatusCreated {
		t.Fatalf("file: %d", code)
	}
	head, _ := h.Index().HeadSeq()

	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/changes", "tok-rep", "", map[string]any{"priority": "high", "comment": "reporter note"})
	if code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("reporter composite = %d %v, want 403 policy_denied", code, out)
	}
	got, comments, _ := h.GetTicket(id, "")
	if len(comments) != 1 || comments[0].Body != "reporter note" {
		t.Fatalf("comments = %+v, want the reporter's comment", comments)
	}
	if got.Priority == "high" {
		t.Fatal("refused update was applied")
	}
	evs, err := h.Index().EventsSince(head, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Type != "comment.created" || evs[0].Payload["batch"] != nil {
		t.Fatalf("events after refusal = %+v, want one untagged comment.created", evs)
	}
}

// On a projected (audience) stream, a batch is delivered with batch_more only
// on an event whose sibling the same stream actually delivers next, live and in
// replay.
func TestProjectedStreamMarksOnlyDeliveredBatchSiblings(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	live := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, live, last)

	if _, _, err := h.UpdateTicketWithComment(last, hub.UpdateWithCommentInput{
		Update:  hub.UpdateTicketInput{Status: strPtr("in_progress"), Actor: "project:beta/agent"},
		Comment: "partner-visible progress",
	}); err != nil {
		t.Fatal(err)
	}
	// A later event closes anything still open, so a dangling batch_more shows.
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "closing beta ticket", Actor: "project:alpha/agent"}); err != nil {
		t.Fatal(err)
	}
	liveFrames := readProjectedFrames(t, live, "closing beta ticket")
	assertBatchSiblings(t, "live", liveFrames, true)

	replay := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), "closing beta ticket")
	assertBatchSiblings(t, "replay", replay, true)
}

// assertBatchSiblings checks that every frame with batch_more is followed by a
// frame of the same batch, and (when wantStatus) that the batch was delivered as
// comment.created with batch_more then ticket.status_changed without it.
func assertBatchSiblings(t *testing.T, label string, frames []sseFrame, wantStatus bool) {
	t.Helper()
	type ev struct {
		Type      string         `json:"type"`
		BatchMore bool           `json:"batch_more"`
		Payload   map[string]any `json:"payload"`
	}
	var evs []ev
	for _, f := range frames {
		if f.data == "" || f.event == "resync_required" {
			continue
		}
		var e ev
		if err := json.NewDecoder(bytes.NewReader([]byte(f.data))).Decode(&e); err != nil {
			t.Fatalf("%s: decode %q: %v", label, f.data, err)
		}
		evs = append(evs, e)
	}
	batchID := func(e ev) string {
		b, _ := e.Payload["batch"].(map[string]any)
		s, _ := b["id"].(string)
		return s
	}
	sawStatus, sawOpen := false, false
	for i, e := range evs {
		if e.BatchMore {
			if i+1 >= len(evs) || batchID(evs[i+1]) == "" || batchID(evs[i+1]) != batchID(e) {
				t.Fatalf("%s: frame %d (%s) has batch_more but the next frame is not its sibling: %+v", label, i, e.Type, evs)
			}
		}
		if e.Type == "comment.created" && e.BatchMore {
			sawOpen = true
		}
		if e.Type == "ticket.status_changed" && batchID(e) != "" {
			sawStatus = true
			if e.BatchMore {
				t.Fatalf("%s: last batch event carries batch_more", label)
			}
		}
	}
	if wantStatus && (!sawStatus || !sawOpen) {
		t.Fatalf("%s: batch not delivered as comment.created (batch_more) then ticket.status_changed: %+v", label, evs)
	}
}
