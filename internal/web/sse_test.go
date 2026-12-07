package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRenderedWebUISSEScript(t *testing.T) {
	r := NewRenderer(false, "")

	var boardBuf bytes.Buffer
	if err := r.RenderBoard(&boardBuf, BoardData{}); err != nil {
		t.Fatalf("RenderBoard: %v", err)
	}

	var ticketBuf bytes.Buffer
	tk := model.Ticket{
		ID:        "TILLR-1",
		Slug:      "sse-test",
		Project:   "tillr",
		Title:     "SSE test ticket",
		Status:    "open",
		Kind:      "bug",
		Priority:  "medium",
		Reporter:  "tester",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := r.RenderTicket(&ticketBuf, tk, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket: %v", err)
	}

	commonWants := []string{
		`new BroadcastChannel("flapboard-sse")`,
		`CHANNEL_NAME = "flapboard-sse"`,
		`LEASE_KEY = "flapboard.sse.leader"`,
		`localStorage.getItem(LEASE_KEY)`,
		`localStorage.setItem(LEASE_KEY`,
		`typeof BroadcastChannel === "undefined"`,
		`new EventSource("/ui/events")`,
		`es.close()`,
		`window.addEventListener("pagehide"`,
		`window.addEventListener("beforeunload"`,
	}

	for _, tc := range []struct {
		name string
		html string
		more []string
	}{
		{
			name: "board.html",
			html: boardBuf.String(),
		},
		{
			name: "ticket.html",
			html: ticketBuf.String(),
			more: []string{
				`/ui/events?ticket=TILLR-1`,
				`payload.ticket_id !== TICKET_ID`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wants := append(append([]string(nil), commonWants...), tc.more...)
			for _, want := range wants {
				if !strings.Contains(tc.html, want) {
					t.Errorf("%s rendered HTML missing %q", tc.name, want)
				}
			}
		})
	}
}
