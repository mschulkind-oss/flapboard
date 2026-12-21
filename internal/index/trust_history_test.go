package index

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"github.com/oklog/ulid/v2"
)

// TestTrustHistoryRoundTripsThroughReindex proves that canonical trust history rebuilds into
// SQLite with no loss: LoadAll -> Rebuild -> ListTrustHistory matches the canonical records, and
// repeating Rebuild is stable.
func TestTrustHistoryRoundTripsThroughReindex(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "task",
		Title:    "trust round trip",
		Reporter: "participant:qa-bot",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, c, err := st.AddComment(tk.ID, "participant:qa-bot", "seen it", "")
	if err != nil {
		t.Fatal(err)
	}
	human := model.TrustChange{NewTrust: model.TrustTrusted, ActorKind: model.TrustActorHuman, Actor: "human:cookie", Reason: "verified"}
	if _, _, err := st.ChangeTicketTrust(tk.ID, human); err != nil {
		t.Fatal(err)
	}
	_, _, cRec, err := st.ChangeCommentTrust(tk.ID, c.ID, model.TrustChange{NewTrust: model.TrustUntrusted, ActorKind: model.TrustActorRule, RuleID: "quarantine", Actor: "rule:quarantine", Reason: "suspicious"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, _, err := st.ChangeTicketTrust(tk.ID, model.TrustChange{NewTrust: model.TrustPeer, ActorKind: model.TrustActorAgent, Actor: "project:tillr/agent", Reason: "peer review"}); err != nil {
		t.Fatal(err)
	}

	canonical, err := st.ListTrustHistory(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonical) != 3 {
		t.Fatalf("canonical history len = %d, want 3", len(canonical))
	}

	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	if _, _, err := idx.Rebuild(projects, bundles); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	first, err := idx.ListTrustHistory(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, canonical) {
		t.Fatalf("indexed history != canonical:\nindexed=%+v\ncanonical=%+v", first, canonical)
	}
	if first[1].ID != cRec.ID || first[1].CommentID != model.NormalizeCommentID(c.ID) || first[1].RuleID != "quarantine" {
		t.Fatalf("comment record lost fields: %+v", first[1])
	}

	if _, _, err := idx.Rebuild(projects, bundles); err != nil {
		t.Fatalf("second Rebuild: %v", err)
	}
	second, err := idx.ListTrustHistory(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("history changed across repeated Rebuild")
	}
}

func trustTestTicket(id string) model.Ticket {
	now := time.Now().UTC().Truncate(time.Second)
	return model.Ticket{ID: id, Project: "tillr", Kind: "task", Title: "t", Status: "open", Trust: model.TrustUntrusted, CreatedAt: now}
}

func trustTestRec(id, ticketID, kind, commentID, newTrust string, at time.Time) model.TrustChange {
	return model.TrustChange{ID: id, TicketID: ticketID, TargetKind: kind, CommentID: commentID, OldTrust: model.TrustUntrusted, NewTrust: newTrust, ActorKind: model.TrustActorHuman, Actor: "human:cookie", Reason: "why", ChangedAt: at}
}

func TestTicketTrustAndEventIsAtomic(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	tk := trustTestTicket("TILLR-1")
	at := time.Now().UTC().Truncate(time.Millisecond)
	tk.Trust = model.TrustTrusted
	rec := trustTestRec(ulid.Make().String(), "TILLR-1", model.TrustTargetTicket, "", model.TrustTrusted, at)
	ev, err := idx.UpsertTicketTrustAndEvent(tk, rec, model.Event{Type: "ticket.trust_changed", Actor: "human:cookie"})
	if err != nil {
		t.Fatalf("UpsertTicketTrustAndEvent: %v", err)
	}
	if ev.Type != "ticket.trust_changed" || ev.TicketID != "TILLR-1" || ev.Project != "tillr" {
		t.Fatalf("event = %+v", ev)
	}
	got, _, err := idx.GetTicket("TILLR-1")
	if err != nil || got.Trust != model.TrustTrusted {
		t.Fatalf("ticket trust = %q err=%v, want trusted", got.Trust, err)
	}

	// A duplicate history ID fails inside the transaction: neither the ticket nor the event may change.
	bad := tk
	bad.Trust = model.TrustUntrusted
	if _, err := idx.UpsertTicketTrustAndEvent(bad, rec, model.Event{Type: "ticket.trust_changed"}); err == nil {
		t.Fatal("duplicate history id accepted")
	}
	got, _, _ = idx.GetTicket("TILLR-1")
	if got.Trust != model.TrustTrusted {
		t.Fatalf("failed transaction leaked ticket trust %q", got.Trust)
	}
	events, err := idx.EventsSince(0, EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if n := countTrustEvents(events); n != 1 {
		t.Fatalf("trust events = %d, want 1 after failed transaction", n)
	}
}

func TestCommentTrustAndEventIsAtomic(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	tk := trustTestTicket("TILLR-1")
	now := time.Now().UTC().Truncate(time.Second)
	c := model.Comment{ID: "c1", TicketID: "TILLR-1", Author: "x", Body: "hi", Trust: model.TrustUntrusted, CreatedAt: now}
	at := time.Now().UTC().Truncate(time.Millisecond)
	c.Trust = model.TrustPeer
	rec := trustTestRec(ulid.Make().String(), "TILLR-1", model.TrustTargetComment, "c1", model.TrustPeer, at)
	if _, err := idx.UpdateCommentTrustAndEvent(tk, c, rec, model.Event{Type: "comment.trust_changed"}); err != nil {
		t.Fatalf("UpdateCommentTrustAndEvent: %v", err)
	}
	got, err := idx.GetComment("TILLR-1", "c1")
	if err != nil || got.Trust != model.TrustPeer {
		t.Fatalf("comment trust = %q err=%v, want peer", got.Trust, err)
	}

	bad := c
	bad.Trust = model.TrustUntrusted
	if _, err := idx.UpdateCommentTrustAndEvent(tk, bad, rec, model.Event{Type: "comment.trust_changed"}); err == nil {
		t.Fatal("duplicate history id accepted")
	}
	got, _ = idx.GetComment("TILLR-1", "c1")
	if got.Trust != model.TrustPeer {
		t.Fatalf("failed transaction leaked comment trust %q", got.Trust)
	}
	events, err := idx.EventsSince(0, EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if n := countTrustEvents(events); n != 1 {
		t.Fatalf("trust events = %d, want 1 after failed transaction", n)
	}
}

func countTrustEvents(events []model.Event) int {
	n := 0
	for _, ev := range events {
		if ev.Type == "ticket.trust_changed" || ev.Type == "comment.trust_changed" {
			n++
		}
	}
	return n
}

func TestListTrustHistoryFiltersAndNeverNil(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	tk := trustTestTicket("TILLR-1")
	now := time.Now().UTC().Truncate(time.Second)
	c := model.Comment{ID: "c1", TicketID: "TILLR-1", Author: "x", Body: "hi", Trust: model.TrustPeer, CreatedAt: now}
	ticketRec := trustTestRec(ulid.Make().String(), "TILLR-1", model.TrustTargetTicket, "", model.TrustTrusted, now)
	commentRec := trustTestRec(ulid.Make().String(), "TILLR-1", model.TrustTargetComment, "c1", model.TrustPeer, now.Add(time.Second))
	if _, err := idx.UpsertTicketTrustAndEvent(tk, ticketRec, model.Event{Type: "ticket.trust_changed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.UpdateCommentTrustAndEvent(tk, c, commentRec, model.Event{Type: "comment.trust_changed"}); err != nil {
		t.Fatal(err)
	}

	all, err := idx.ListTrustHistory("TILLR-1", "")
	if err != nil || len(all) != 2 || all[0].ID != ticketRec.ID || all[1].ID != commentRec.ID {
		t.Fatalf("all = %+v err=%v, want ticket then comment", all, err)
	}
	only, err := idx.ListTrustHistory("TILLR-1", " C1 ")
	if err != nil || len(only) != 1 || only[0].ID != commentRec.ID {
		t.Fatalf("comment filter = %+v err=%v, want only comment record", only, err)
	}
	bogus, err := idx.ListTrustHistory("TILLR-1", "bad id!")
	if err != nil || bogus == nil || len(bogus) != 0 {
		t.Fatalf("non-matching comment filter = %#v err=%v, want non-nil empty", bogus, err)
	}
	none, err := idx.ListTrustHistory("TILLR-9", "")
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("unknown ticket = %#v err=%v, want non-nil empty", none, err)
	}
	noComment, err := idx.ListTrustHistory("TILLR-1", "c9")
	if err != nil || noComment == nil || len(noComment) != 0 {
		t.Fatalf("unknown comment = %#v err=%v, want non-nil empty", noComment, err)
	}
}

func TestMoveRekeysTrustHistoryAndKeepsRecordedID(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	tk := trustTestTicket("INBOX-1")
	now := time.Now().UTC().Truncate(time.Second)
	rec := trustTestRec(ulid.Make().String(), "INBOX-1", model.TrustTargetTicket, "", model.TrustTrusted, now)
	if _, err := idx.UpsertTicketTrustAndEvent(tk, rec, model.Event{Type: "ticket.trust_changed"}); err != nil {
		t.Fatal(err)
	}
	moved := trustTestTicket("TILLR-7")
	moved.Trust = model.TrustTrusted
	moved.Aliases = []string{"INBOX-1"}
	if _, err := idx.MoveTicketAndEvent("INBOX-1", moved, nil, model.Event{Type: "ticket.moved"}); err != nil {
		t.Fatalf("MoveTicketAndEvent: %v", err)
	}
	got, err := idx.ListTrustHistory("TILLR-7", "")
	if err != nil || len(got) != 1 || got[0].ID != rec.ID || got[0].TicketID != "INBOX-1" {
		t.Fatalf("moved history = %+v err=%v, want one record with recorded_ticket_id INBOX-1", got, err)
	}
	viaAlias, err := idx.ListTrustHistory("INBOX-1", "")
	if err != nil || len(viaAlias) != 1 || viaAlias[0].ID != rec.ID {
		t.Fatalf("alias history = %+v err=%v, want moved record", viaAlias, err)
	}
}
