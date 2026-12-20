package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestMergeTicketRouteAndDuplicateExposure(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, true)
	srv.tokens = append(srv.tokens,
		config.ResolvedToken{
			Name:  "alpha-maintainer",
			Value: "tok-maint",
			Bindings: []model.ProjectBinding{
				{Project: "alpha", Role: model.RoleMaintainer},
				{Project: "beta", Role: model.RoleMaintainer},
			},
		},
		config.ResolvedToken{
			Name:  "alpha-viewer",
			Value: "tok-view",
			Bindings: []model.ProjectBinding{
				{Project: "alpha", Role: model.RoleViewer},
			},
		},
	)

	target, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Kind:    "bug",
		Title:   "Canonical flaky timeout",
		Actor:   "project:alpha/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket target: %v", err)
	}
	source, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Kind:    "bug",
		Title:   "Duplicate flaky timeout",
		Actor:   "project:consumer/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket source: %v", err)
	}
	if _, err := h.UpdateTicket(source.ID, hub.UpdateTicketInput{
		AddWatchers: []string{"project:other/agent"},
		Actor:       "project:alpha/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket add watcher: %v", err)
	}
	betaTicket, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "beta",
		Kind:    "bug",
		Title:   "Beta ticket",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}

	postMerge := func(srcID, token, scopeProject string, body map[string]any) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets/"+srcID+"/merge", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Actor", "project:alpha/agent")
		req.Header.Set("Content-Type", "application/json")
		if scopeProject != "" {
			req.Header.Set("X-Scope-Project", scopeProject)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("POST merge: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// Viewer cannot merge (403).
	if code, _ := postMerge(source.ID, "tok-view", "", map[string]any{"into": target.ID}); code != http.StatusForbidden {
		t.Fatalf("viewer merge status = %d, want 403", code)
	}

	// Cross-project scope isolation returns 404.
	if code, _ := postMerge(source.ID, "tok-maint", "alpha", map[string]any{"into": betaTicket.ID}); code != http.StatusNotFound {
		t.Fatalf("cross-scope merge status = %d, want 404", code)
	}

	// Missing 'into' returns 400.
	if code, _ := postMerge(source.ID, "tok-maint", "", map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("missing into status = %d, want 400", code)
	}

	// Maintainer merge succeeds (200).
	code, raw := postMerge(source.ID, "tok-maint", "", map[string]any{"into": target.ID, "reason": "same root bug"})
	if code != http.StatusOK {
		t.Fatalf("merge status = %d body=%s, want 200", code, raw)
	}
	var res struct {
		Source struct {
			Status      string `json:"status"`
			DuplicateOf string `json:"duplicate_of"`
		} `json:"source"`
		Target struct {
			Watchers []string `json:"watchers"`
		} `json:"target"`
		TransferredWatchers []string `json:"transferred_watchers"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("decode merge response: %v", err)
	}
	if res.Source.Status != "closed" || res.Source.DuplicateOf != target.ID {
		t.Fatalf("merge source = %+v, want closed duplicate_of=%s", res.Source, target.ID)
	}
	if !slices.Contains(res.Target.Watchers, "project:consumer/agent") || !slices.Contains(res.Target.Watchers, "project:other/agent") {
		t.Fatalf("target watchers = %v, want transferred consumer + other", res.Target.Watchers)
	}

	// GET /v1/tickets/{id}, /v1/tickets, /v1/search, and /v1/tickets/{id}/graph all expose duplicate_of.
	getJSON := func(path string) []byte {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer tok-maint")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d", path, resp.StatusCode)
		}
		b, _ := io.ReadAll(resp.Body)
		return b
	}

	if b := getJSON("/v1/tickets/" + source.ID); !bytes.Contains(b, []byte(`"duplicate_of":"`+target.ID+`"`)) {
		t.Fatalf("show missing duplicate_of: %s", b)
	}
	if b := getJSON("/v1/tickets?project=alpha"); !bytes.Contains(b, []byte(`"duplicate_of":"`+target.ID+`"`)) {
		t.Fatalf("list missing duplicate_of: %s", b)
	}
	if b := getJSON("/v1/search?q=flaky&project=alpha"); !bytes.Contains(b, []byte(`"duplicate_of":"`+target.ID+`"`)) {
		t.Fatalf("search missing duplicate_of: %s", b)
	}
	if b := getJSON("/v1/tickets/" + source.ID + "/graph"); !bytes.Contains(b, []byte(`"duplicate_of":"`+target.ID+`"`)) {
		t.Fatalf("graph missing duplicate_of: %s", b)
	}
}
