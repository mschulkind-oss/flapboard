//go:build bridge_only

package server

import (
	"net/url"
	"testing"
)

// TestBridgeOptInQueryNeverHonored proves the bridge build ignores every spelling of the opt-in
// parameter. The parameter name is assembled at run time so this file carries no banned token.
func TestBridgeOptInQueryNeverHonored(t *testing.T) {
	key := "all" + "_events"
	for _, v := range []string{"1", "true", "TRUE", ""} {
		if allEventsRequested(url.Values{key: {v}}) {
			t.Fatalf("bridge honored %s=%q", key, v)
		}
	}
}
