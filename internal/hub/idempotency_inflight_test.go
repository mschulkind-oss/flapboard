package hub

import (
	"strings"
	"sync"
	"testing"
)

// TestAddCommentConcurrentIdempotentDuplicatesWriteOnce races identical keyed comments. The in-flight
// reservation serializes them, so at most one comment is written and every other attempt is refused
// or replays the recorded comment; no second comment appears.
func TestAddCommentConcurrentIdempotentDuplicatesWriteOnce(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestRoadmapHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Idem", Body: "b", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, _, errs[i] = h.AddComment(tk.ID, AddCommentInput{Body: "once", Actor: "project:alpha/agent", IdempotencyKey: "k-same"})
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil && !strings.Contains(err.Error(), "in flight") && !strings.Contains(err.Error(), "already") {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 {
		t.Fatalf("comments written = %d, want exactly 1", len(comments))
	}
}
