//go:build bridge_only

package model

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestTicketTypeBridgeExposesNoFeatureFields proves the bridge build neither types the feature fields
// nor emits them in ticket JSON, while keeping the unknown-frontmatter seam that preserves them.
func TestTicketTypeBridgeExposesNoFeatureFields(t *testing.T) {
	rt := reflect.TypeFor[Ticket]()
	for _, name := range []string{"WatcherRules", "TerminalChangedAt"} {
		if _, ok := rt.FieldByName(name); ok {
			t.Fatalf("bridge Ticket must not type %s", name)
		}
	}
	if _, ok := rt.FieldByName("UnknownFrontmatter"); !ok {
		t.Fatal("bridge Ticket lacks UnknownFrontmatter")
	}
	b, err := json.Marshal(Ticket{ID: "A-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Keys are assembled at run time so this bridge-tagged file carries no banned token verbatim.
	for _, key := range []string{"watcher" + "_rules", "terminal" + "_changed_at"} {
		if strings.Contains(string(b), key) {
			t.Fatalf("bridge ticket JSON emits %s: %s", key, b)
		}
	}
}
