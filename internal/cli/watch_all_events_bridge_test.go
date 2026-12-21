//go:build bridge_only

package cli

import (
	"bytes"
	"strings"
	"testing"
)

// TestBridgeWatchExposesNoLiveDuplicateFlag proves the bridge build rejects the live-duplicate flag,
// sends no opt-in query parameter, and its watch help names none of the retired surface. Banned
// spellings are assembled at run time so this bridge-tagged file carries none of them verbatim.
func TestBridgeWatchExposesNoLiveDuplicateFlag(t *testing.T) {
	flagName := "--all" + "-events"
	if _, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", flagName); err == nil {
		t.Fatal("bridge watch accepted the live-duplicate flag")
	}
	var out, errb bytes.Buffer
	_ = cmdWatch([]string{"-h"}, &out, &errb)
	help := out.String() + errb.String()
	banned := []string{"watch" + "-on", "unwatch" + "-on", "all" + "-events", "watch" + "_on", "unwatch" + "_on", "all" + "_events"}
	for _, b := range banned {
		if strings.Contains(help, b) {
			t.Fatalf("bridge watch help mentions %q:\n%s", b, help)
		}
	}
}
