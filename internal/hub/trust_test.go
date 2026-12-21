package hub

import (
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestTrustRuleAndPrincipalChangesAreAttributed(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestRoadmapHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Attr", Actor: "system"})
	if err != nil {
		t.Fatal(err)
	}
	_, rec, err := h.ApplyTicketTrustRule(tk.ID, "dep-bot", model.TrustPeer, "matched dependency bot")
	if err != nil {
		t.Fatalf("ApplyTicketTrustRule: %v", err)
	}
	if rec.ActorKind != model.TrustActorRule || rec.RuleID != "dep-bot" || rec.Actor != "rule:dep-bot" {
		t.Fatalf("rule attribution = %+v", rec)
	}
	p := policy.Principal{ID: "participant:alice", Kind: policy.PrincipalProject}
	_, rec2, err := h.ChangeTicketTrust(tk.ID, p, model.TrustTrusted, "reviewed")
	if err != nil {
		t.Fatalf("ChangeTicketTrust: %v", err)
	}
	if rec2.ActorKind != model.TrustActorAgent || rec2.Actor != "participant:alice" || rec2.RuleID != "" {
		t.Fatalf("principal attribution = %+v", rec2)
	}

	// A no-op change is refused and writes no history record.
	if _, _, err := h.ChangeTicketTrust(tk.ID, p, model.TrustTrusted, "again"); err != store.ErrTrustUnchanged {
		t.Fatalf("no-op err = %v, want ErrTrustUnchanged", err)
	}
	hist, err := h.ListTrustHistory(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 {
		t.Fatalf("history len = %d, want 2", len(hist))
	}
}

func TestTrustEventPayloadOmitsReasonAndBody(t *testing.T) {
	t.Parallel()
	tk := model.Ticket{ID: "ALPHA-1", Project: "alpha", Body: "SECRET BODY"}
	c := model.Comment{ID: "c1", Body: "SECRET COMMENT"}
	rec := model.TrustChange{ID: "h1", TargetKind: model.TrustTargetComment, CommentID: "c1", OldTrust: model.TrustUntrusted, NewTrust: model.TrustPeer, ActorKind: model.TrustActorAgent, Actor: "participant:x", Reason: "SECRET REASON"}
	ev := trustEvent(tk, rec, &c)
	for k, v := range ev.Payload {
		s, _ := v.(string)
		if k == "reason" || strings.Contains(s, "SECRET") {
			t.Fatalf("payload leaked %q=%v", k, v)
		}
	}
	if ev.Payload["comment_id"] != "c1" {
		t.Fatalf("comment_id missing: %v", ev.Payload)
	}
}
