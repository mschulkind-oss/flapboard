package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestResponseRevisionSkewIsNotFallenBack checks that a plain 404 from response-revision is reported
// as version skew, and nothing falls back to the ordinary /responses or /comments routes.
func TestResponseRevisionSkewIsNotFallenBack(t *testing.T) {
	var hits []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdComment([]string{"ALPHA-1", "--body", "hi", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z",
		"--response", "answered", "--respondent", "human:owner", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdComment err = %v, want version-skew error", err)
	}
	if len(hits) != 1 || !strings.HasSuffix(hits[0], "/response-revision") {
		t.Fatalf("requests = %v, want exactly one to /response-revision", hits)
	}
}

// TestResponseRevisionRoutesToDedicatedRoute checks --revision with --response posts the revision to
// /response-revision with the outcome and respondent, and never to /responses.
func TestResponseRevisionRoutesToDedicatedRoute(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","ticket_id":"ALPHA-1","body":"hi","response":{"outcome":"answered","respondent":"human:owner"}}`))
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	rev := "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"
	err := cmdComment([]string{"ALPHA-1", "--body", "hi", "--revision", rev,
		"--response", "answered", "--respondent", "human:owner", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, nil, &stdout, &stderr)
	if err != nil {
		t.Fatalf("cmdComment: %v", err)
	}
	if len(paths) != 1 || !strings.HasSuffix(paths[0], "/response-revision") {
		t.Fatalf("paths = %v, want one /response-revision", paths)
	}
	if bodies[0]["revision"] != rev || bodies[0]["outcome"] != "answered" || bodies[0]["respondent"] != "human:owner" {
		t.Fatalf("body = %v, want revision, outcome and respondent", bodies[0])
	}
}
