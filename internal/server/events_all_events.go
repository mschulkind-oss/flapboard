//go:build !bridge_only

package server

import (
	"net/url"
	"strings"
)

// allEventsRequested reports whether a live events query opts in to all_events delivery.
func allEventsRequested(q url.Values) bool {
	return q.Get("all_events") == "1" || strings.EqualFold(q.Get("all_events"), "true")
}
