package hub

import (
	"slices"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestMergeTicketTransfersWatchersClearsAttentionAndSurvivesReindex(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestRoadmapHub(t)

	target, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Kind:    "bug",
		Title:   "Canonical root bug",
		Body:    "Root cause tracking ticket",
		Actor:   "project:alpha/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket target: %v", err)
	}
	source, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Kind:    "bug",
		Title:   "Duplicate symptom report",
		Body:    "Same crash from consumer repo",
		Actor:   "project:consumer-a/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket source: %v", err)
	}
	if _, _, _, err := h.AddComment(source.ID, AddCommentInput{
		Body:  "Additional stack trace evidence",
		Actor: "project:consumer-b/agent",
	}); err != nil {
		t.Fatalf("AddComment source: %v", err)
	}

	// Before merge, alpha has 2 open tickets and source shows up in attention for alpha.
	beforeAtt, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatalf("ListAttention before: %v", err)
	}
	hasSourceAtt := false
	for _, it := range beforeAtt {
		if it.TicketID == source.ID {
			hasSourceAtt = true
		}
	}
	if !hasSourceAtt {
		t.Fatalf("expected source %s in alpha attention before merge, got %+v", source.ID, beforeAtt)
	}

	res, err := h.MergeTicket(source.ID, MergeTicketInput{
		TargetID: target.ID,
		Actor:    "project:alpha/agent",
		Reason:   "same root cause cluster",
	})
	if err != nil {
		t.Fatalf("MergeTicket: %v", err)
	}

	// 1. Source transitioned to terminal closed + duplicate_of = target.ID.
	if res.Source.Status != "closed" {
		t.Fatalf("source status = %q, want closed", res.Source.Status)
	}
	if res.Source.DuplicateOf != target.ID {
		t.Fatalf("source duplicate_of = %q, want %q", res.Source.DuplicateOf, target.ID)
	}

	// 2. Watchers + reporter transferred onto target (deduplicated).
	for _, w := range []string{"project:consumer-a/agent", "project:consumer-b/agent"} {
		if !slices.Contains(res.Target.Watchers, w) {
			t.Fatalf("target watchers %v missing transferred watcher %q", res.Target.Watchers, w)
		}
		if !slices.Contains(res.TransferredWatchers, w) {
			t.Fatalf("TransferredWatchers %v missing %q", res.TransferredWatchers, w)
		}
	}

	// 3. Bidirectional cross-reference comments recorded with reason + source comment count.
	if !strings.Contains(res.SourceComment.Body, target.DisplayID()) || !strings.Contains(res.SourceComment.Body, "same root cause cluster") {
		t.Fatalf("source comment = %q, want target display ID and reason", res.SourceComment.Body)
	}
	if !strings.Contains(res.TargetComment.Body, source.DisplayID()) || !strings.Contains(res.TargetComment.Body, "1 prior comment") {
		t.Fatalf("target comment = %q, want source display ID and comment count", res.TargetComment.Body)
	}

	// 4. Merged source is cleared from attention and excluded from default open-ticket counts.
	afterAtt, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatalf("ListAttention after: %v", err)
	}
	for _, it := range afterAtt {
		if it.TicketID == source.ID {
			t.Fatalf("merged source %s must not remain in attention: %+v", source.ID, it)
		}
	}
	summaries, err := h.ListProjectSummaries()
	if err != nil {
		t.Fatalf("ListProjectSummaries: %v", err)
	}
	for _, ps := range summaries {
		if ps.Slug == "alpha" && ps.OpenCount != 1 {
			t.Fatalf("alpha open_count = %d, want 1 (excluding merged duplicate)", ps.OpenCount)
		}
	}

	// 5. Reindex from canonical Markdown preserves duplicate_of and transferred watchers.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	reSource, _, err := h.GetTicket(source.ID, "")
	if err != nil {
		t.Fatalf("GetTicket source after reindex: %v", err)
	}
	if reSource.DuplicateOf != target.ID || reSource.Status != "closed" {
		t.Fatalf("post-reindex source = %+v, want closed duplicate_of=%s", reSource, target.ID)
	}
	reTarget, _, err := h.GetTicket(target.ID, "")
	if err != nil {
		t.Fatalf("GetTicket target after reindex: %v", err)
	}
	if !slices.Contains(reTarget.Watchers, "project:consumer-a/agent") {
		t.Fatalf("post-reindex target watchers %v lost transferred watcher", reTarget.Watchers)
	}

	// 6. Invalid merges are refused: self-merge, merging into a duplicate, and re-merging elsewhere.
	if _, err := h.MergeTicket(target.ID, MergeTicketInput{TargetID: target.ID, Actor: "project:alpha/agent"}); err == nil {
		t.Fatalf("expected self-merge to fail")
	}
	third, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Third ticket", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket third: %v", err)
	}
	if _, err := h.MergeTicket(third.ID, MergeTicketInput{TargetID: source.ID, Actor: "project:alpha/agent"}); err == nil {
		t.Fatalf("expected merging into an already-duplicate ticket to fail")
	}
	if _, err := h.MergeTicket(source.ID, MergeTicketInput{TargetID: third.ID, Actor: "project:alpha/agent"}); err == nil {
		t.Fatalf("expected re-merging source into a different target to fail")
	}
}

func TestMergeExternalBoardUsesDismissedStatus(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestRoadmapHub(t)

	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "ext-dep", Type: model.BoardTypeExternal}); err != nil {
		t.Fatalf("AdoptProject ext-dep: %v", err)
	}
	tgt, _, err := h.CreateTicket(CreateTicketInput{Project: "ext-dep", Kind: "bug", Title: "Upstream issue", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket tgt: %v", err)
	}
	src, _, err := h.CreateTicket(CreateTicketInput{Project: "ext-dep", Kind: "bug", Title: "Duplicate upstream issue", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket src: %v", err)
	}
	res, err := h.MergeTicket(src.ID, MergeTicketInput{TargetID: tgt.ID, Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("MergeTicket external: %v", err)
	}
	if res.Source.Status != "dismissed" || res.Source.DuplicateOf != tgt.ID {
		t.Fatalf("external merged source = status:%q duplicate_of:%q, want dismissed / %s", res.Source.Status, res.Source.DuplicateOf, tgt.ID)
	}
}
