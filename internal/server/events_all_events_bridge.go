//go:build bridge_only

package server

import "net/url"

// allEventsRequested is the bridge build's refusal: the bridge never honors the opt-in query parameter.
func allEventsRequested(url.Values) bool {
	return false
}
