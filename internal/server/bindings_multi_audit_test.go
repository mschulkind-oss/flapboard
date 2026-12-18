package server

import (
	"bytes"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// bindingsAttr extracts the value of the structured log attribute key from a request log line, or "".
func bindingsAttr(line, key string) string {
	for _, field := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(field, key+"="); ok {
			return v
		}
	}
	return ""
}

// TestMultiProjectBridgeSyncAuditsEveryBinding: an allowed two-project bridge sync logs both
// bindings, identically for both payload orders and both token binding orders, and never
// records the asserted X-Actor as participant or binding.
func TestMultiProjectBridgeSyncAuditsEveryBinding(t *testing.T) {
	t.Parallel()
	allowBoth := []model.PolicyRule{{ID: "bridge-maint", Principals: []string{"binding:alpha:maintainer", "binding:beta:maintainer"}, Actions: []string{"bridge:sync"}, Effect: "allow"}}
	const spoof = "project:alpha/agent"
	var seen []string
	for _, tok := range []string{tokBothAB, tokBothBA} {
		for _, order := range [][]string{{"alpha", "beta"}, {"beta", "alpha"}} {
			var logs bytes.Buffer
			ts, _, _ := newMutationPolicyServer(t, &logs, allowBoth)
			payload := model.BridgeSyncPayload{Bridge: "link"}
			for i, proj := range order {
				payload.Tickets = append(payload.Tickets, model.BridgeTicketPayload{RemoteID: "r" + string(rune('1'+i)), Project: proj, Title: "bridged " + proj})
			}
			if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/bridges/link/sync", tok, spoof, payload); code != http.StatusOK {
				t.Fatalf("two-project bridge sync (%s, %v) = %d %v, want 200", tok, order, code, out)
			}
			line := findRequestLine(t, logs.String(), "/v1/bridges/link/sync")
			if got := bindingsAttr(line, "bindings"); got != "alpha:maintainer,beta:maintainer" {
				t.Fatalf("bindings = %q, want alpha:maintainer,beta:maintainer; line: %s", got, line)
			}
			if strings.Contains(line, " binding=") || strings.Contains(line, "participant=project:") || strings.Contains(line, "participant="+spoof) {
				t.Fatalf("multi-project audit must not use a single binding or X-Actor: %s", line)
			}
			if !strings.Contains(line, "actor="+spoof) {
				t.Fatalf("X-Actor should remain informational: %s", line)
			}
			seen = append(seen, bindingsAttr(line, "participant")+" "+bindingsAttr(line, "bindings"))
		}
	}
	// Participant follows the token name; the bindings list is identical in every case.
	want := []string{"participant:both-ab alpha:maintainer,beta:maintainer", "participant:both-ab alpha:maintainer,beta:maintainer",
		"participant:both-ba alpha:maintainer,beta:maintainer", "participant:both-ba alpha:maintainer,beta:maintainer"}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("case %d audit = %q, want %q", i, seen[i], want[i])
		}
	}
}

// TestMultiProjectBridgeSyncDenialRecordsDenyingBinding: allowed on alpha, denied on beta. The
// request is 403 and the audit records only the denying binding.
func TestMultiProjectBridgeSyncDenialRecordsDenyingBinding(t *testing.T) {
	t.Parallel()
	// Explicit deny on beta:reporter so the denial is attributed to that binding (a default deny has none).
	allowAlphaOnly := []model.PolicyRule{
		{ID: "bridge-alpha", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{"bridge:sync"}, Effect: "allow"},
		{ID: "bridge-beta-deny", Principals: []string{"binding:beta:reporter"}, Actions: []string{"bridge:sync"}, Effect: "deny"},
	}
	var logs bytes.Buffer
	ts, _, _ := newMutationPolicyServer(t, &logs, allowAlphaOnly)
	payload := model.BridgeSyncPayload{Bridge: "link", Tickets: []model.BridgeTicketPayload{
		{RemoteID: "r1", Project: "alpha", Title: "a"}, {RemoteID: "r2", Project: "beta", Title: "b"}}}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/bridges/link/sync", tokMixAB, "project:alpha/agent", payload); code != http.StatusForbidden {
		t.Fatalf("mixed bridge sync = %d %v, want 403", code, out)
	}
	line := findRequestLine(t, logs.String(), "/v1/bridges/link/sync")
	if got := bindingsAttr(line, "binding"); got != "beta:reporter" {
		t.Fatalf("binding = %q, want beta:reporter; line: %s", got, line)
	}
	if strings.Contains(line, "alpha:maintainer") || strings.Contains(line, "bindings=") {
		t.Fatalf("denial must record only the denying binding: %s", line)
	}
}

// TestCrossProjectMoveAuditsBothBindings: a maintainer on both projects moves a ticket alpha -> beta;
// the audit records both bindings and the X-Actor is never the participant.
func TestCrossProjectMoveAuditsBothBindings(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ts, _, _ := newMutationPolicyServer(t, &logs, nil)
	id := fileMutationTicket(t, ts, tokBothAB, "alpha")
	const spoof = "project:alpha/agent"
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/move", tokBothAB, spoof, map[string]any{"project": "beta"}); code != http.StatusOK {
		t.Fatalf("cross-project move = %d %v, want 200", code, out)
	}
	line := findRequestLine(t, logs.String(), "/v1/tickets/"+id+"/move")
	if got := bindingsAttr(line, "bindings"); got != "alpha:maintainer,beta:maintainer" {
		t.Fatalf("move bindings = %q, want alpha:maintainer,beta:maintainer; line: %s", got, line)
	}
	if got := bindingsAttr(line, "participant"); got != "participant:both-ab" {
		t.Fatalf("move participant = %q; line: %s", got, line)
	}
}

// TestMoveDeniedRecordsDenyingSide: a reporter on the source project is denied the move, and the
// audit records only that single denying binding.
func TestMoveDeniedRecordsDenyingSide(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ts, _, _ := newMutationPolicyServer(t, &logs, nil)
	id := fileMutationTicket(t, ts, tokBothAB, "alpha")
	// tok-rep is a reporter on alpha only: it cannot move (denied on the source side).
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/move", "tok-rep", "", map[string]any{"project": "beta"}); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("reporter move = %d, want 403/404", code)
	}
	line := findRequestLine(t, logs.String(), "/v1/tickets/"+id+"/move")
	if strings.Contains(line, "bindings=") {
		t.Fatalf("single denying side must not list multiple bindings: %s", line)
	}
}
