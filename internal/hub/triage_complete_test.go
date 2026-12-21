package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// newTriageHub mirrors newSyncHub but also returns the store directory so tests can corrupt
// canonical sidecars directly.
func newTriageHub(t *testing.T) (*Hub, string) {
	t.Helper()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	cfg := &config.Config{StoreDir: storeDir, DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	return h, storeDir
}

// triageTicket files an untrusted GitHub ticket of the given kind authored by bob.
func triageTicket(t *testing.T, h *Hub, kind, key string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: kind, Title: "Report " + key,
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: key, Kind: "issue", State: "open"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// setLifecycle forces the canonical lifecycle state (and optionally status) of a ticket.
func setLifecycle(t *testing.T, h *Hub, id, lifecycle, status string) model.Ticket {
	t.Helper()
	tk, err := h.Store().UpdateTicket(id, func(x *model.Ticket) error {
		x.LifecycleState = lifecycle
		if status != "" {
			x.Status = status
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// setRepair sets the project's external repair default (verified, label, or ask).
func setRepair(t *testing.T, storeDir, repair string) {
	t.Helper()
	path := filepath.Join(storeDir, "proj", "external-defaults.yaml")
	if err := os.WriteFile(path, []byte("repair: "+repair+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func triageEvents(t *testing.T, h *Hub) []model.Event {
	t.Helper()
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == "ticket.triage_completed" {
			out = append(out, ev)
		}
	}
	return out
}

func lifecycleOnDisk(t *testing.T, h *Hub, id string) string {
	t.Helper()
	tk, _, err := h.Store().GetTicket(id)
	if err != nil {
		t.Fatal(err)
	}
	return tk.LifecycleState
}

func TestCompleteTriageRoutesByOutcome(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name     string
		kind     string
		repair   string
		verify   bool
		wantTo   string
		wantEff  policy.Effect
		wantFrom string
	}{
		{name: "verified bug allows build", kind: "bug", verify: true, wantTo: "building", wantEff: policy.EffectAllow, wantFrom: "triaging"},
		{name: "repair label bug allows build", kind: "bug", repair: model.RepairLabel, wantTo: "building", wantEff: policy.EffectAllow, wantFrom: "triaging"},
		{name: "repair ask bug requires approval", kind: "bug", repair: model.RepairAsk, wantTo: "awaiting_build_approval", wantEff: policy.EffectRequireHuman, wantFrom: "triaging"},
		{name: "verified feature requires approval", kind: "feature", verify: true, wantTo: "awaiting_build_approval", wantEff: policy.EffectRequireHuman, wantFrom: "triaging"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, storeDir := newTriageHub(t)
			tk := triageTicket(t, h, tc.kind, "o/r#1")
			setLifecycle(t, h, tk.ID, "triaging", "")
			if tc.repair != "" {
				setRepair(t, storeDir, tc.repair)
			}
			if tc.verify {
				if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice"); err != nil {
					t.Fatal(err)
				}
			}
			out, err := h.CompleteTriage(ctx, tk.ID, policy.HumanPrincipal(), "")
			if tc.wantEff == policy.EffectAllow && err != nil {
				t.Fatalf("expected allow, got %v", err)
			}
			if tc.wantEff == policy.EffectRequireHuman && err != nil {
				t.Fatalf("expected require_human, got %v", err)
			}
			if out.To != tc.wantTo || out.From != tc.wantFrom {
				t.Fatalf("transition = %q -> %q, want %q -> %q", out.From, out.To, tc.wantFrom, tc.wantTo)
			}
			if out.Decision.Effect != tc.wantEff {
				t.Fatalf("effect = %q, want %q", out.Decision.Effect, tc.wantEff)
			}
			if got := lifecycleOnDisk(t, h, tk.ID); got != tc.wantTo {
				t.Fatalf("canonical lifecycle = %q, want %q", got, tc.wantTo)
			}
			evs := triageEvents(t, h)
			if len(evs) != 1 || evs[0].Payload["to_lifecycle"] != tc.wantTo || evs[0].Payload["policy_effect"] != string(tc.wantEff) {
				t.Fatalf("events = %+v, want one triage_completed to %s", evs, tc.wantTo)
			}
		})
	}
}

func TestCompleteTriageDenyWritesNothing(t *testing.T) {
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "bug", "o/r#2")
	setLifecycle(t, h, tk.ID, "triaging", "")
	_, err := h.CompleteTriage(context.Background(), tk.ID, policy.HumanPrincipal(), "")
	var denied *TriageDeniedError
	if !errors.Is(err, ErrTriageDenied) || !errors.As(err, &denied) {
		t.Fatalf("unverified bug must be ErrTriageDenied, got %v", err)
	}
	if denied.Decision.Effect != policy.EffectDeny || denied.Ticket.ID != tk.ID {
		t.Fatalf("denied payload = %+v", denied)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "triaging" {
		t.Fatalf("deny must leave lifecycle triaging, got %q", got)
	}
	if evs := triageEvents(t, h); len(evs) != 0 {
		t.Fatalf("deny must emit no event, got %+v", evs)
	}
}

func TestCompleteTriageMalformedSidecarFailsClosed(t *testing.T) {
	h, storeDir := newTriageHub(t)
	tk := triageTicket(t, h, "bug", "o/r#3")
	setLifecycle(t, h, tk.ID, "triaging", "")
	if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice"); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(storeDir, "*", "*"))
	var dir string
	for _, m := range matches {
		if base := filepath.Base(m); base == tk.ID || strings.HasPrefix(base, tk.ID+"-") {
			dir = m
		}
	}
	if dir == "" {
		t.Fatalf("ticket dir for %s not found under %s", tk.ID, storeDir)
	}
	if err := os.WriteFile(filepath.Join(dir, "defect-verification.md"), []byte("not frontmatter at all\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := h.CompleteTriage(context.Background(), tk.ID, policy.HumanPrincipal(), "")
	if err == nil || errors.Is(err, ErrTriageDenied) {
		t.Fatalf("malformed sidecar must fail closed with an error, got %v", err)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "triaging" {
		t.Fatalf("malformed sidecar must not transition, got %q", got)
	}
	if evs := triageEvents(t, h); len(evs) != 0 {
		t.Fatalf("malformed sidecar must emit no event, got %+v", evs)
	}
}

func TestCompleteTriageLifecycleEligibility(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	mk := func(key string) model.Ticket { return triageTicket(t, h, "feature", key) }

	conflicts := map[string]func() model.Ticket{
		"quarantined": func() model.Ticket { return setLifecycle(t, h, mk("o/r#10").ID, "quarantined", "") },
		"building":    func() model.Ticket { return setLifecycle(t, h, mk("o/r#11").ID, "building", "") },
		"awaiting_build_approval": func() model.Ticket {
			return setLifecycle(t, h, mk("o/r#13").ID, "awaiting_build_approval", "")
		},
		"terminal": func() model.Ticket { return setLifecycle(t, h, mk("o/r#12").ID, "triaging", "closed") },
		"plain internal": func() model.Ticket {
			tk, _, err := h.CreateTicket(CreateTicketInput{Project: "proj", Kind: "feature", Title: "internal", Actor: "tester"})
			if err != nil {
				t.Fatal(err)
			}
			return setLifecycle(t, h, tk.ID, "", "")
		},
	}
	for name, mkTicket := range conflicts {
		tk := mkTicket()
		if _, err := h.CompleteTriage(ctx, tk.ID, policy.HumanPrincipal(), ""); !errors.Is(err, ErrOutboxConflict) {
			t.Fatalf("%s: want ErrOutboxConflict, got %v", name, err)
		}
	}

	// Eligible progressed-from values: "admitted" and external "" both route, preserving prior value.
	adm := setLifecycle(t, h, mk("o/r#20").ID, "admitted", "")
	out, err := h.CompleteTriage(ctx, adm.ID, policy.HumanPrincipal(), "")
	if err != nil || out.From != "admitted" || out.To != "awaiting_build_approval" {
		t.Fatalf("admitted: out=%+v err=%v", out, err)
	}
	ext := setLifecycle(t, h, mk("o/r#21").ID, "", "")
	out, err = h.CompleteTriage(ctx, ext.ID, policy.HumanPrincipal(), "")
	if err != nil || out.From != "" || out.To != "awaiting_build_approval" {
		t.Fatalf("external empty lifecycle: out=%+v err=%v", out, err)
	}
}

func TestCompleteTriageHostHumanRequireHumanStillQueuesApproval(t *testing.T) {
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#30")
	setLifecycle(t, h, tk.ID, "triaging", "")
	out, err := h.CompleteTriage(context.Background(), tk.ID, policy.HumanPrincipal(), "")
	if err != nil || out.To != "awaiting_build_approval" {
		t.Fatalf("host human require_human must queue approval, out=%+v err=%v", out, err)
	}
}

func TestCompleteTriageAgentPrincipalDrivesPolicyAndActor(t *testing.T) {
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#50")
	setLifecycle(t, h, tk.ID, "triaging", "")
	agent := policy.PrincipalFromToken(config.ResolvedToken{Name: "triager", Kind: "project"}, "")
	if agent.IsHuman {
		t.Fatal("test precondition: agent principal must not be human")
	}
	out, err := h.CompleteTriage(context.Background(), tk.ID, agent, "")
	if err != nil || out.To != "awaiting_build_approval" {
		t.Fatalf("agent require_human must queue approval, out=%+v err=%v", out, err)
	}
	evs := triageEvents(t, h)
	if len(evs) != 1 || evs[0].Actor != agent.ID {
		t.Fatalf("want one triage_completed event with actor %q, got %+v", agent.ID, evs)
	}
	if evs[0].Payload["policy_effect"] != string(policy.EffectRequireHuman) {
		t.Fatalf("policy_effect = %v, want require_human", evs[0].Payload["policy_effect"])
	}
}

func TestCompleteTriageConcurrentEmitsOneEvent(t *testing.T) {
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#40")
	setLifecycle(t, h, tk.ID, "triaging", "")

	const n = 2
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.CompleteTriage(context.Background(), tk.ID, policy.HumanPrincipal(), "")
		}(i)
	}
	wg.Wait()
	ok, conflict := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrOutboxConflict):
			conflict++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("want one success and one conflict, got ok=%d conflict=%d", ok, conflict)
	}
	if evs := triageEvents(t, h); len(evs) != 1 {
		t.Fatalf("want exactly one triage_completed event, got %d", len(evs))
	}
}
