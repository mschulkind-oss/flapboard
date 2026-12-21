package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCommentRevisionSkewIsNotFallenBack checks a plain 404 from comment-revision is reported as
// version skew and nothing falls back to the ordinary /comments route.
func TestCommentRevisionSkewIsNotFallenBack(t *testing.T) {
	var hits []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdComment([]string{"ALPHA-1", "--body", "hi", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("cmdComment err = %v, want version-skew error", err)
	}
	for _, p := range hits {
		if strings.HasSuffix(p, "/comments") {
			t.Fatalf("fell back to ordinary comments route: %v", hits)
		}
	}
}

// TestCommentRevisionFlagNeedsToken checks an empty --revision is refused before any request.
func TestCommentRevisionFlagNeedsToken(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := cmdComment([]string{"ALPHA-1", "--body", "hi", "--revision", "  ", "--url", "http://127.0.0.1:1", "--token", "t", "--as", "project:alpha/agent"}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--revision requires") {
		t.Fatalf("cmdComment err = %v, want --revision refusal", err)
	}
}
