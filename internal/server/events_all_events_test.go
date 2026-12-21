//go:build !bridge_only

package server

import (
	"net/url"
	"testing"
)

func TestAllEventsRequestedParsesOptIn(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE"} {
		if !allEventsRequested(url.Values{"all_events": {v}}) {
			t.Fatalf("all_events=%q not honored", v)
		}
	}
	if allEventsRequested(url.Values{}) || allEventsRequested(url.Values{"all_events": {"0"}}) {
		t.Fatal("all_events honored without opt-in")
	}
}
