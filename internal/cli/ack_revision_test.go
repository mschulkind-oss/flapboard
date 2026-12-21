package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestAckRevisionRefusesMultipleIDs checks --revision names exactly one ticket. It fails before any
// request is sent, so no hub is needed.
func TestAckRevisionRefusesMultipleIDs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := cmdAck([]string{"ALPHA-1", "ALPHA-2", "--revision", "ALPHA-1~x~c1~y", "--url", "http://127.0.0.1:1", "--token", "t", "--as", "project:alpha/agent"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "exactly one ticket ID") {
		t.Fatalf("cmdAck err = %v, want exactly-one-ID refusal", err)
	}
}

// TestAckRevisionSkewIsNotFallenBack checks a plain 404 from the dedicated route is reported as
// version skew and nothing falls back to the ordinary /ack route.
func TestAckRevisionSkewIsNotFallenBack(t *testing.T) {
	var hits []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdAck([]string{"ALPHA-1", "--revision", "ALPHA-1~x~c1~y", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdAck err = %v, want version-skew error", err)
	}
	for _, p := range hits {
		if strings.HasSuffix(p, "/ack") && !strings.HasSuffix(p, "/ack-revision") {
			t.Fatalf("fell back to ordinary ack route: %v", hits)
		}
	}
}
