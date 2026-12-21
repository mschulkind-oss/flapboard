package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// projectedAlphaBetaGrant lets the partner bridge read tickets in alpha and beta as an audience member.
func projectedAlphaBetaGrant() model.PolicyRule {
	r := projectedPartnerGrant()
	r.Projects = []string{"alpha", "beta"}
	return r
}

// lastIDOf returns the final non-empty SSE id in frames.
func lastIDOf(frames []sseFrame) string {
	var id string
	for _, f := range frames {
		if f.id != "" {
			id = f.id
		}
	}
	return id
}

// TestEventsAudienceShrinkWithdrawsAndResyncsBeforeVisibleEvent: a deny rule withdraws one readable beta
// ticket from the audience caller while alpha stays readable. The open filtered stream stays silent for the
// out-of-filter alpha event, then resyncs into the recomputed projected space before the next visible event.
// Live, replay, /v1/health, and /v1/attention agree on the recomputed cursor, and the old cursor is rejected.
func TestEventsAudienceShrinkWithdrawsAndResyncsBeforeVisibleEvent(t *testing.T) {
	t.Parallel()
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{projectedAlphaBetaGrant()}}, projectedPartnerSharing)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "idea", Title: "withdrawn idea", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket idea: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha kept", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	last := seedBetaTickets(t, h)

	ch := openProjectedEvents(t, ts, provPartnerTok, "", "project=beta&since=0")
	pre := readProjectedFrames(t, ch, last)
	oldCursor := lastIDOf(pre)
	if oldCursor == "" {
		t.Fatalf("no cursor before shrink: %+v", pre)
	}
	oldEpoch := strings.Split(oldCursor, ":")[0]

	// Withdraw the idea ticket: a project-level deny for kind idea leaves beta and alpha readable otherwise.
	path := filepath.Join(h.Store().Root(), "beta", "project.yaml")
	deny := "policy:\n  rules:\n    - id: hide-ideas\n      effect: deny\n      kinds: [idea]\n      actions: [ticket:read]\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open project.yaml: %v", err)
	}
	if _, err := f.WriteString(deny); err != nil {
		t.Fatalf("write deny: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close project.yaml: %v", err)
	}

	// An out-of-filter readable event: the filtered stream must stay silent for it.
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha after shrink", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha after shrink: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "visible after shrink", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket beta after shrink: %v", err)
	}
	frames := readProjectedFrames(t, ch, "visible after shrink")
	for _, f := range frames {
		if strings.Contains(f.data, "withdrawn idea") {
			t.Fatalf("open stream revealed withdrawn ticket: %+v", f)
		}
		if strings.Contains(f.data, "alpha after shrink") {
			t.Fatalf("filtered stream leaked out-of-filter alpha event: %+v", f)
		}
	}
	n := len(frames)
	if n < 2 || frames[n-2].event != "resync_required" {
		t.Fatalf("want resync_required immediately before the visible event, got %+v", frames)
	}
	health := healthOf(t, ts, provPartnerTok)
	res := resyncFrameOf(t, frames[n-2:n-1])
	if res["epoch"] != health["epoch"] || res["head_seq"] != health["head_seq"] {
		t.Fatalf("resync=%v, want health %v/%v", res, health["epoch"], health["head_seq"])
	}
	if frames[n-1].id != fmt.Sprintf("%v:%v", health["epoch"], health["head_seq"]) {
		t.Fatalf("live id %q, health %v:%v", frames[n-1].id, health["epoch"], health["head_seq"])
	}
	if health["epoch"] == oldEpoch {
		t.Fatalf("shrink kept projected epoch %q", oldEpoch)
	}

	// The old cursor is rejected on reconnect; replay from zero agrees with the live cursor.
	rejected := readUntilResync(t, openProjectedEvents(t, ts, provPartnerTok, "", "project=beta&since="+oldCursor))
	if got := resyncFrameOf(t, rejected); got["epoch"] != health["epoch"] {
		t.Fatalf("old cursor resync=%v, want epoch %v", got, health["epoch"])
	}
	replay := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "project=beta&since=0"), "visible after shrink")
	if lastIDOf(replay) != frames[n-1].id {
		t.Fatalf("replay last id %q, live %q", lastIDOf(replay), frames[n-1].id)
	}
	for _, f := range replay {
		if strings.Contains(f.data, "withdrawn idea") {
			t.Fatalf("replay revealed withdrawn ticket: %+v", f)
		}
	}
	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=beta", provPartnerTok, "", "", nil)
	if att := decodeJSONMap(t, body); att["epoch"] != health["epoch"] {
		t.Fatalf("attention epoch=%v, health %v", att["epoch"], health["epoch"])
	}
}

// TestEventsAudienceTopicExpansionKeepsCallerWideSeq: a ?for= stream expands to beta's subscribed topics, so
// an alpha event carrying that topic matches the filter but stays hidden. Live and replayed cursors still
// equal /v1/health and /v1/attention, and the hidden event does not consume a projected sequence.
func TestEventsAudienceTopicExpansionKeepsCallerWideSeq(t *testing.T) {
	t.Parallel()
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{projectedPartnerGrant()}}, projectedPartnerSharing)
	if _, err := h.UpdateProject("beta", hub.UpdateProjectInput{AddTopics: []string{"ops"}, Actor: "human:admin"}); err != nil {
		t.Fatalf("UpdateProject beta topics: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha ops hidden", Topics: []string{"ops"}, Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha ops: %v", err)
	}
	last := seedBetaTickets(t, h)

	ch := openProjectedEvents(t, ts, provPartnerTok, "", "for=beta&since=0")
	frames := readProjectedFrames(t, ch, last)
	for _, f := range frames {
		if strings.Contains(f.data, "alpha ops hidden") {
			t.Fatalf("topic expansion leaked hidden alpha event: %+v", f)
		}
	}
	health := healthOf(t, ts, provPartnerTok)
	want := fmt.Sprintf("%v:%v", health["epoch"], health["head_seq"])
	if got := lastIDOf(frames); got != want {
		t.Fatalf("live last id %q, health %s", got, want)
	}

	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha live ops", Topics: []string{"ops"}, Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha live: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "beta live ops", Topics: []string{"ops"}, Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket beta live: %v", err)
	}
	live := readProjectedFrames(t, ch, "beta live ops")
	for _, f := range live {
		if strings.Contains(f.data, "alpha live ops") {
			t.Fatalf("live topic expansion leaked hidden alpha event: %+v", f)
		}
	}
	health = healthOf(t, ts, provPartnerTok)
	want = fmt.Sprintf("%v:%v", health["epoch"], health["head_seq"])
	if got := lastIDOf(live); got != want {
		t.Fatalf("live last id %q, health %s", got, want)
	}
	if got := projSeqOf(t, lastIDOf(live)); got != projSeqOf(t, lastIDOf(frames))+1 {
		t.Fatalf("hidden alpha event consumed a projected seq: before %q, after %q", lastIDOf(frames), lastIDOf(live))
	}
	replay := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "for=beta&since=0"), "beta live ops")
	if got := lastIDOf(replay); got != want {
		t.Fatalf("replay last id %q, health %s", got, want)
	}
	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=beta", provPartnerTok, "", "", nil)
	if att := decodeJSONMap(t, body); att["epoch"] != health["epoch"] {
		t.Fatalf("attention epoch=%v, health %v", att["epoch"], health["epoch"])
	}
}

// TestEventsAudienceOpenStreamReindexControlEventHasSeqZero: an already-open audience stream that receives an
// unpersisted control event after reindex sends a projected resync before the control frame, and the control
// frame carries seq 0 with the projected epoch.
func TestEventsAudienceOpenStreamReindexControlEventHasSeqZero(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, ch, last)

	if _, err := h.NotifyExternalChange(); err != nil {
		t.Fatalf("NotifyExternalChange: %v", err)
	}
	frames := readProjectedFrames(t, ch, "store.reindexed")
	n := len(frames)
	if n < 2 || frames[n-2].event != "resync_required" {
		t.Fatalf("want resync_required before the control frame, got %+v", frames)
	}
	health := healthOf(t, ts, provPartnerTok)
	res := resyncFrameOf(t, frames[n-2:n-1])
	if res["epoch"] != health["epoch"] || res["head_seq"] != health["head_seq"] {
		t.Fatalf("resync=%v, want health %v/%v", res, health["epoch"], health["head_seq"])
	}
	ctl := frames[n-1]
	if !strings.Contains(ctl.data, `"seq":0`) {
		t.Fatalf("control frame lacks seq 0: %+v", ctl)
	}
	if strings.Contains(ctl.data, fmt.Sprintf(`"epoch":"%s"`, h.Epoch())) {
		t.Fatalf("control frame leaked global epoch: %+v", ctl)
	}
	if !strings.Contains(ctl.data, fmt.Sprintf(`"epoch":"%v"`, health["epoch"])) {
		t.Fatalf("control frame epoch != projected %v: %+v", health["epoch"], ctl)
	}
}
