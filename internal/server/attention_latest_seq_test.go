package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestAttentionLatestSeqCarriesRealMaxSeq: an attention item whose ticket has event rows reports the
// ticket's real MAX(seq), not zero, so cursor-based filtering can use it.
func TestAttentionLatestSeqCarriesRealMaxSeq(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("adopt tillr: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "targeted with events", Actor: "project:other/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: "latest event", Actor: "project:other/agent"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	head, err := h.HeadSeq()
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	if head <= 0 {
		t.Fatalf("head seq = %d, want > 0", head)
	}

	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=tillr", token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention status = %d: %s", code, body)
	}
	var res struct {
		Items []model.AttentionItem `json:"items"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal attention: %v", err)
	}
	for _, it := range res.Items {
		if it.TicketID == tk.ID {
			if it.LatestSeq != head {
				t.Fatalf("item %s (%s) latest_seq = %d, want real MAX(seq) %d", it.TicketID, it.Reason, it.LatestSeq, head)
			}
			return
		}
	}
	t.Fatalf("attention did not list %s: %+v", tk.ID, res.Items)
}
