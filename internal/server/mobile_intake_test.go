package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newMobileIntakeTestServer(t *testing.T) (*httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	cfg := &config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens: []config.TokenEntry{
			{Name: "router", Value: "tok-router"},
			{Name: "mobile-owner", Value: "tok-mobile-owner", Provenance: "mobile:voice"},
			{Name: "mobile-peer", Value: "tok-mobile-peer", Provenance: "mobile:tablet", Trust: model.TrustPeer},
			{Name: "mobile-untrusted", Value: "tok-mobile-untrusted", Provenance: "mobile:audio", Trust: model.TrustUntrusted},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(h, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h
}

func doIdemReq(t *testing.T, method, url, token, actor, idemKey string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequest(method, url, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestMobileIntakeProvenanceTrustOverridesAndIdempotency(t *testing.T) {
	ts, h := newMobileIntakeTestServer(t)

	// Owner mobile token (no explicit trust) defaults to trusted via human:<name> actor.
	code, out := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets", "tok-mobile-owner", "human:matt", "mobile-idem-1", map[string]any{
		"project": "inbox",
		"kind":    "idea",
		"title":   "Walk note: fix router backup",
		"body":    "Check nightly backup script on the NAS.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create owner ticket status = %d, body = %+v", code, out)
	}
	ownerID := out["id"].(string)
	if got := out["provenance"]; got != "mobile:voice" {
		t.Fatalf("owner provenance = %v, want mobile:voice", got)
	}
	tk, _, err := h.GetTicket(ownerID, "")
	if err != nil {
		t.Fatal(err)
	}
	if tk.EffectiveTrust() != model.TrustTrusted {
		t.Fatalf("owner EffectiveTrust() = %q, want %q", tk.EffectiveTrust(), model.TrustTrusted)
	}

	// Offline retry with same Idempotency-Key returns 200 and the exact same ticket ID.
	code, replay := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets", "tok-mobile-owner", "human:matt", "mobile-idem-1", map[string]any{
		"project": "inbox",
		"kind":    "idea",
		"title":   "Walk note: fix router backup",
		"body":    "Check nightly backup script on the NAS.",
	})
	if code != http.StatusOK || replay["id"] != ownerID {
		t.Fatalf("replay status = %d id = %v, want 200 / %s", code, replay["id"], ownerID)
	}

	// Explicit trust overrides stamp both tickets and comments.
	for _, tc := range []struct {
		name  string
		token string
		prov  string
		trust string
	}{
		{"peer", "tok-mobile-peer", "mobile:tablet", model.TrustPeer},
		{"untrusted", "tok-mobile-untrusted", "mobile:audio", model.TrustUntrusted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets", tc.token, "human:matt", "", map[string]any{
				"project": "inbox",
				"kind":    "idea",
				"title":   "Note from " + tc.name,
				"body":    "Dictated body",
			})
			if code != http.StatusCreated {
				t.Fatalf("create %s ticket status = %d, body = %+v", tc.name, code, out)
			}
			id := out["id"].(string)
			tk, _, err := h.GetTicket(id, "")
			if err != nil {
				t.Fatal(err)
			}
			if tk.Provenance != tc.prov || tk.EffectiveTrust() != tc.trust {
				t.Fatalf("%s ticket got prov=%q trust=%q, want prov=%q trust=%q", tc.name, tk.Provenance, tk.EffectiveTrust(), tc.prov, tc.trust)
			}

			cCode, cOut := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets/"+id+"/comments", tc.token, "human:matt", "comment-idem-"+tc.name, map[string]any{
				"body": "Follow-up reply",
			})
			if cCode != http.StatusCreated {
				t.Fatalf("comment %s status = %d, body = %+v", tc.name, cCode, cOut)
			}
			cid := cOut["id"].(string)
			_, comments, err := h.GetTicket(id, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(comments) != 1 || comments[0].Provenance != tc.prov || comments[0].EffectiveTrust() != tc.trust {
				t.Fatalf("%s comment got %+v, want prov=%q trust=%q", tc.name, comments, tc.prov, tc.trust)
			}

			// Replaying comment Idempotency-Key returns 200 and same comment ID.
			cCode2, cOut2 := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets/"+id+"/comments", tc.token, "human:matt", "comment-idem-"+tc.name, map[string]any{
				"body": "Follow-up reply",
			})
			if cCode2 != http.StatusOK || cOut2["id"] != cid {
				t.Fatalf("comment replay status = %d id = %v, want 200 / %s", cCode2, cOut2["id"], cid)
			}
		})
	}
}

func TestMobileIntakeExternalRouterContract(t *testing.T) {
	ts, h := newMobileIntakeTestServer(t)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "backplane", DisplayName: "Backplane", Actor: "human:matt"}); err != nil {
		t.Fatal(err)
	}

	// 1. Mobile client posts raw dump to inbox.
	code, created := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets", "tok-mobile-owner", "human:matt", "walk-note-42", map[string]any{
		"project": "inbox",
		"kind":    "idea",
		"title":   "Set up weekly NAS snapshot check",
		"body":    "Need a reminder to verify snapshots are rotating.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create raw dump = %d: %+v", code, created)
	}
	rawID := created["id"].(string)

	// 2. External router posts clarifying comment.
	code, clarify := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets/"+rawID+"/comments", "tok-router", "project:router/agent", "", map[string]any{
		"body": "Should this land in backplane or begonias?",
	})
	if code != http.StatusCreated {
		t.Fatalf("router clarify = %d: %+v", code, clarify)
	}

	// 3. Mobile client replies in-app on the raw ticket.
	code, reply := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets/"+rawID+"/comments", "tok-mobile-owner", "human:matt", "walk-note-42-reply-1", map[string]any{
		"body":      "Put it in backplane.",
		"parent_id": clarify["id"],
	})
	if code != http.StatusCreated {
		t.Fatalf("mobile reply = %d: %+v", code, reply)
	}

	// 4. Router moves raw ticket into destination line and resolves it.
	code, moved := doIdemReq(t, http.MethodPost, ts.URL+"/v1/tickets/"+rawID+"/move", "tok-router", "project:router/agent", "", map[string]any{
		"project": "backplane",
	})
	if code != http.StatusOK {
		t.Fatalf("router move = %d: %+v", code, moved)
	}
	destID := moved["ticket"].(map[string]any)["id"].(string)
	code, resolved := doIdemReq(t, http.MethodPatch, ts.URL+"/v1/tickets/"+destID, "tok-router", "project:router/agent", "", map[string]any{
		"status": "resolved",
	})
	if code != http.StatusOK || resolved["status"] != "resolved" {
		t.Fatalf("router resolve = %d: %+v", code, resolved)
	}

	// Original inbox ID still resolves via alias to the moved ticket with full history intact.
	tk, comments, err := h.GetTicket(rawID, "")
	if err != nil {
		t.Fatal(err)
	}
	if tk.ID != destID || tk.Project != "backplane" || tk.Status != "resolved" || tk.EffectiveTrust() != model.TrustTrusted {
		t.Fatalf("final ticket = %+v", tk)
	}
	if len(comments) != 2 {
		t.Fatalf("len(comments) = %d, want 2", len(comments))
	}
}
