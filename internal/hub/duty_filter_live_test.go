//go:build !bridge_only

package hub

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestDutyFilterLiveAndReplayAgree proves that a live SSE subscription and a reconnect replay make the same
// project-duty decision for a rule-snapshotted status change, and that a project's own status change is
// suppressed for that project (self-actor rule).
func TestDutyFilterLiveAndReplayAgree(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	defer func() { _ = h.Close() }()
	for _, slug := range []string{"alpha", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.store.UpdateProject("alpha", func(p *model.Project) error {
		p.Visibility = model.VisibilityPeers
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "project:gamma/agent", WatchOn: []string{"in_progress", "resolved"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	f := index.EventFilter{ForProjects: []string{"gamma"}}
	live, err := h.SubscribeGroups(ctx, f, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Cancel()
	head := live.HeadSeq

	inProgress := "in_progress"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "project:alpha/agent", Status: &inProgress}); err != nil {
		t.Fatal(err)
	}
	var liveSeqs []int64
	for len(liveSeqs) == 0 {
		select {
		case group := <-live.Live:
			for _, ev := range group {
				liveSeqs = append(liveSeqs, ev.Seq)
			}
		case <-ctx.Done():
			t.Fatal("no live delivery for rule-snapshotted status change")
		}
	}

	replay, err := h.SubscribeGroups(ctx, f, live.Epoch, head, true)
	if err != nil {
		t.Fatal(err)
	}
	defer replay.Cancel()
	var replaySeqs []int64
	for _, ev := range replay.Replay {
		replaySeqs = append(replaySeqs, ev.Seq)
	}
	if !slices.Equal(liveSeqs, replaySeqs) {
		t.Fatalf("live seqs %v != replay seqs %v", liveSeqs, replaySeqs)
	}

	// gamma's own status change is snapshotted for gamma (its resolved rule matches) but must not wake gamma.
	resolved := "resolved"
	before := live.HeadSeq
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "project:gamma/agent", Status: &resolved}); err != nil {
		t.Fatal(err)
	}
	evs, err := h.Index().EventsSince(before, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var sawSelf bool
	for _, ev := range evs {
		if ev.Type != "ticket.status_changed" || ev.Actor != "project:gamma/agent" {
			continue
		}
		sawSelf = true
		if snap, _ := ev.Payload[index.DutyProjectsKey].([]any); !slices.Contains(anyStrings(snap), "gamma") {
			t.Fatalf("self status change snapshot %v should name gamma so suppression is the only guard", snap)
		}
		if f.Matches(ev) {
			t.Fatalf("self-actor event %+v delivered to gamma", ev)
		}
	}
	if !sawSelf {
		t.Fatal("expected gamma's own status_changed event")
	}
}

func anyStrings(in []any) []string {
	var out []string
	for _, v := range in {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
