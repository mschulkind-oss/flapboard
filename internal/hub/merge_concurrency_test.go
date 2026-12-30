package hub

import (
	"sync"
	"testing"
)

// TestMergeTicketConcurrentCycleAttemptsNeverFormCycle races two opposite merges (A into B and B into A).
// The merge lock makes them serial, so exactly one succeeds and the pair never become mutual duplicates.
func TestMergeTicketConcurrentCycleAttemptsNeverFormCycle(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestRoadmapHub(t)
	mk := func(title string) string {
		tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: title, Body: "b", Actor: "project:alpha/agent"})
		if err != nil {
			t.Fatalf("CreateTicket %s: %v", title, err)
		}
		return tk.ID
	}
	a, b := mk("Alpha"), mk("Beta")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = h.MergeTicket(a, MergeTicketInput{TargetID: b, Actor: "project:alpha/agent"})
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = h.MergeTicket(b, MergeTicketInput{TargetID: a, Actor: "project:alpha/agent"})
	}()
	wg.Wait()

	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("successful merges = %d (errs %v), want exactly 1", ok, errs)
	}
	ta, _, _ := h.GetTicket(a, "")
	tb, _, _ := h.GetTicket(b, "")
	if ta.DuplicateOf != "" && tb.DuplicateOf != "" {
		t.Fatalf("mutual duplicates formed a cycle: %q <-> %q", ta.DuplicateOf, tb.DuplicateOf)
	}
}
