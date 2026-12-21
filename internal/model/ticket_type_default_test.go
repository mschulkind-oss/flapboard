//go:build !bridge_only

package model

import (
	"reflect"
	"testing"
)

// TestTicketTypeDefaultModelsFeatureFields proves the default build types the feature fields and
// still keeps the unknown-frontmatter seam.
func TestTicketTypeDefaultModelsFeatureFields(t *testing.T) {
	rt := reflect.TypeFor[Ticket]()
	for _, name := range []string{"WatcherRules", "TerminalChangedAt", "UnknownFrontmatter"} {
		if _, ok := rt.FieldByName(name); !ok {
			t.Fatalf("default Ticket lacks %s", name)
		}
	}
}
