package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newBridgeSyncCLIHub(t *testing.T, bridges []config.BridgeConfig) *hub.Hub {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db"), Bridges: bridges}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestStartBridgeSyncSkippedUnderReadOnly(t *testing.T) {
	h := newBridgeSyncCLIHub(t, []config.BridgeConfig{{
		Name: "peer", RemoteURL: "https://peer.example.net", Projects: []string{"proj"}, Direction: model.BridgeDirectionPull,
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	if startBridgeSync(ctx, h, true, &out) {
		t.Fatal("startBridgeSync must be skipped under --read-only")
	}
}

func TestStartBridgeSyncNoBridgesIsNoop(t *testing.T) {
	h := newBridgeSyncCLIHub(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	if startBridgeSync(ctx, h, false, &out) {
		t.Fatal("startBridgeSync with no bridges must not start a loop")
	}
}

func TestStartBridgeSyncStartsWhenConfigured(t *testing.T) {
	h := newBridgeSyncCLIHub(t, []config.BridgeConfig{{
		Name: "peer", RemoteURL: "https://peer.example.net", Projects: []string{"proj"}, Direction: model.BridgeDirectionPull,
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	if !startBridgeSync(ctx, h, false, &out) {
		t.Fatal("startBridgeSync should start for a configured bridge")
	}
}
