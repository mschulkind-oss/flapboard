package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func sseFrame(t *testing.T, ev model.Event) string {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return "id: " + ev.Cursor() + "\nevent: " + ev.Type + "\ndata: " + string(b) + "\n\n"
}

func actionableFixtureEvents() []model.Event {
	base := model.Event{Epoch: "ep1", Project: "tillr", TicketID: "t1", DisplayID: "TILLR-12", Actor: "project:tillr/agent"}
	acked := base
	acked.Seq, acked.Type = 1, "ticket.acked"
	openToProgress := base
	openToProgress.Seq, openToProgress.Type, openToProgress.Status = 2, "ticket.status_changed", "in_progress"
	openToProgress.Payload = map[string]any{"from": "open", "to": "in_progress"}
	toResolved := base
	toResolved.Seq, toResolved.Type, toResolved.Status = 3, "ticket.status_changed", "resolved"
	toResolved.Payload = map[string]any{"from": "in_progress", "to": "resolved"}
	toNeedsInfo := base
	toNeedsInfo.Seq, toNeedsInfo.Type, toNeedsInfo.Status = 4, "ticket.status_changed", "needs_info"
	toNeedsInfo.Payload = map[string]any{"from": "open", "to": "needs_info"}
	comment := base
	comment.Seq, comment.Type, comment.Actor = 5, "comment.created", "human:matt"
	comment.Payload = map[string]any{"comment_id": "c1"}
	created := base
	created.Seq, created.Type = 6, "ticket.created"
	return []model.Event{acked, openToProgress, toResolved, toNeedsInfo, comment, created}
}

// runRender feeds evs through consumeSSEStreamRender and returns stdout, the final lastCursor, and printed.
func runRender(t *testing.T, r watchRender, once bool, evs []model.Event) (string, *string, bool) {
	t.Helper()
	var body strings.Builder
	for _, ev := range evs {
		body.WriteString(sseFrame(t, ev))
	}
	var out bytes.Buffer
	cursor := ""
	printed := false
	observer := func(_ string, _ int64) error { return nil }
	if _, err := consumeSSEStreamRender(strings.NewReader(body.String()), r, once, nil, &cursor, &printed, &out, observer); err != nil {
		t.Fatalf("consume: %v", err)
	}
	return out.String(), &cursor, printed
}

func TestWatchActionablePredicate(t *testing.T) {
	cases := map[string]struct {
		ev   model.Event
		want bool
	}{
		"acked":                 {model.Event{Type: "ticket.acked"}, false},
		"open->in_progress":     {model.Event{Type: "ticket.status_changed", Payload: map[string]any{"from": "open", "to": "in_progress"}}, false},
		"in_progress->resolved": {model.Event{Type: "ticket.status_changed", Payload: map[string]any{"from": "in_progress", "to": "resolved"}}, true},
		"open->needs_info":      {model.Event{Type: "ticket.status_changed", Payload: map[string]any{"from": "open", "to": "needs_info"}}, true},
		"comment":               {model.Event{Type: "comment.created"}, true},
		"ticket.created":        {model.Event{Type: "ticket.created"}, true},
	}
	for name, tc := range cases {
		if got := watchEventActionable(tc.ev); got != tc.want {
			t.Errorf("%s: watchEventActionable = %v, want %v", name, got, tc.want)
		}
	}
}

func TestWatchActionableFiltersPassiveEvents(t *testing.T) {
	out, cursor, printed := runRender(t, watchRender{actionable: true}, false, actionableFixtureEvents())
	if strings.Contains(out, "ticket.acked") {
		t.Errorf("ticket.acked leaked through --actionable:\n%s", out)
	}
	for _, want := range []string{"ticket.status_changed", "comment.created", "ticket.created"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in --actionable output:\n%s", want, out)
		}
	}
	if got := strings.Count(out, "\n"); got != 4 {
		t.Errorf("want 4 delivered events, got %d:\n%s", got, out)
	}
	if *cursor != "ep1:6" || !printed {
		t.Errorf("cursor = %q printed=%v, want ep1:6 true", *cursor, printed)
	}
}

func TestWatchWithoutActionableKeepsEverything(t *testing.T) {
	out, _, _ := runRender(t, watchRender{}, false, actionableFixtureEvents())
	if got := strings.Count(out, "\n"); got != 6 {
		t.Errorf("default output must be unchanged and deliver all 6 events, got %d:\n%s", got, out)
	}
	if !strings.Contains(out, "ticket.acked") {
		t.Errorf("default output dropped ticket.acked:\n%s", out)
	}
}

func TestWatchActionableOnceWaitsPastPassiveEvents(t *testing.T) {
	evs := actionableFixtureEvents()[:3] // acked, open->in_progress, in_progress->resolved
	out, _, printed := runRender(t, watchRender{actionable: true}, true, evs)
	if !printed {
		t.Fatalf("--once must still print the first actionable event")
	}
	if got := strings.Count(out, "\n"); got != 1 || !strings.Contains(out, "resolved") {
		t.Errorf("--once should stop after the first actionable event, got:\n%s", out)
	}
}

func TestWatchCompactOneLinePerEvent(t *testing.T) {
	out, _, _ := runRender(t, watchRender{compact: true}, false, actionableFixtureEvents())
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 6 {
		t.Fatalf("want 6 lines, got %d:\n%s", len(lines), out)
	}
	for _, want := range []string{
		"TILLR-12 · comment c1 by human:matt (seq 5)",
		"TILLR-12 · status in_progress -> resolved by project:tillr/agent (seq 3)",
		"TILLR-12 · ticket.created by project:tillr/agent (seq 6)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing compact line %q in:\n%s", want, out)
		}
	}
}

func TestWatchCompactWithActionableAndJSONPrecedence(t *testing.T) {
	out, _, _ := runRender(t, watchRender{compact: true, actionable: true}, false, actionableFixtureEvents())
	if got := strings.Count(out, "\n"); got != 4 {
		t.Errorf("compact+actionable want 4 lines, got %d:\n%s", got, out)
	}
	jsonOut, _, _ := runRender(t, watchRender{asJSON: true, compact: true}, false, actionableFixtureEvents()[4:5])
	var ev model.Event
	if err := json.Unmarshal([]byte(strings.TrimSpace(jsonOut)), &ev); err != nil {
		t.Fatalf("--json must win over --compact, got %q: %v", jsonOut, err)
	}
}

func TestWatchHelpDocumentsActionableAndCompact(t *testing.T) {
	var stdout, stderr bytes.Buffer
	_ = Run([]string{"watch", "--help"}, strings.NewReader(""), &stdout, &stderr)
	out := stderr.String() + stdout.String()
	for _, want := range []string{"--actionable", "--compact"} {
		if !strings.Contains(out, want) {
			t.Errorf("watch --help missing %s:\n%s", want, out)
		}
	}
}

func TestWatchFlagsAdvertisedInDocsAndSchema(t *testing.T) {
	for _, args := range [][]string{{"docs", "--output", "json"}, {"__schema"}} {
		var stdout, stderr bytes.Buffer
		if code := Run(args, strings.NewReader(""), &stdout, &stderr); code != 0 {
			t.Fatalf("%v exit %d: %s", args, code, stderr.String())
		}
		for _, want := range []string{"--actionable", "--compact"} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v output missing %s", args, want)
			}
		}
	}
}

func TestWatchActionableKeepsRepingStatusChange(t *testing.T) {
	ev := model.Event{Epoch: "ep1", Seq: 2, Type: "ticket.status_changed", Targets: []string{"tillr"}, Payload: map[string]any{"from": "open", "to": "in_progress"}}
	if !watchEventActionable(ev) {
		t.Fatalf("open->in_progress with explicit reping targets must stay actionable")
	}
	bare := model.Event{Type: "ticket.status_changed", Payload: map[string]any{"from": "open", "to": "in_progress"}}
	if watchEventActionable(bare) {
		t.Fatalf("open->in_progress without targets must stay passive")
	}
	evs := []model.Event{ev}
	out, cursor, printed := runRender(t, watchRender{actionable: true}, false, evs)
	if !printed || strings.Count(out, "\n") != 1 || *cursor != "ep1:2" {
		t.Fatalf("reping wake was dropped: printed=%v cursor=%q out=%q", printed, *cursor, out)
	}
}

func TestFormatCompactAttentionSingleLine(t *testing.T) {
	it := model.AttentionItem{DisplayID: "TILLR-12", Reason: "pending", Status: "open", ForProject: "tillr", Title: "first line\n  second\tline"}
	got := formatCompactAttention(it)
	if strings.ContainsAny(got, "\n\r") {
		t.Fatalf("compact attention must be one line, got %q", got)
	}
	want := "TILLR-12 · attention pending (open) for tillr: first line second line"
	if got != want {
		t.Fatalf("formatCompactAttention = %q, want %q", got, want)
	}
}
