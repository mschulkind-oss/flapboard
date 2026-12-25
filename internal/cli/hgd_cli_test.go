package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// captured records one request seen by the fake hub.
type captured struct {
	method, path, rawQuery string
	body                   map[string]any
	hasBody                bool
}

// fakeHub returns a server that records every request and answers with status and body.
func fakeHub(t *testing.T, status int, reply string, log *[]captured) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := captured{method: r.Method, path: r.URL.Path, rawQuery: r.URL.RawQuery}
		if r.Body != nil && r.ContentLength != 0 {
			var b map[string]any
			if err := json.NewDecoder(r.Body).Decode(&b); err == nil {
				c.body = b
				c.hasBody = true
			}
		}
		*log = append(*log, c)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
}

func TestFileActionRequestAndHumanRankBody(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusCreated, `{"id":"ALPHA-1","display_id":"ALPHA-1","title":"x"}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	args := []string{"file", "--project", "alpha", "--title", "Run it", "--request", "action", "--human-rank", "3",
		"--force", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}
	if rc := Run(args, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("file rc=%d stderr=%s", rc, stderr.String())
	}
	if len(log) != 1 || log[0].path != "/v1/requests" {
		t.Fatalf("requests = %+v, want one POST /v1/requests", log)
	}
	if log[0].body["type"] != "action" {
		t.Fatalf("type = %v, want action", log[0].body["type"])
	}
	if got, ok := log[0].body["human_rank"].(float64); !ok || got != 3 {
		t.Fatalf("human_rank = %v, want 3", log[0].body["human_rank"])
	}
}

func TestFileOmitsHumanRankWhenUnset(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusCreated, `{"id":"ALPHA-1","display_id":"ALPHA-1","title":"x"}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	args := []string{"file", "--project", "alpha", "--title", "Plain", "--force", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}
	if rc := Run(args, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("file rc=%d stderr=%s", rc, stderr.String())
	}
	if _, ok := log[0].body["human_rank"]; ok {
		t.Fatalf("body has human_rank without the flag: %v", log[0].body)
	}
}

func TestCommentKeepOpenSentOnBothResponseRoutes(t *testing.T) {
	rev := "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"
	cases := []struct {
		name string
		args []string
		path string
	}{
		{"responses", []string{"ALPHA-1", "--body", "ok", "--response", "completed", "--keep-open", "--respondent", "human:owner"}, "/responses"},
		{"response-revision", []string{"ALPHA-1", "--body", "ok", "--response", "declined", "--keep-open", "--revision", rev, "--respondent", "human:owner"}, "/response-revision"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var log []captured
			ts := fakeHub(t, http.StatusOK, `{"id":"c1","ticket_id":"ALPHA-1","body":"ok","response":{"outcome":"completed","respondent":"human:owner"}}`, &log)
			defer ts.Close()
			var stdout, stderr bytes.Buffer
			args := append(tc.args, "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent")
			if rc := Run(append([]string{"comment"}, args...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
				t.Fatalf("comment rc=%d stderr=%s", rc, stderr.String())
			}
			if len(log) != 1 || !strings.HasSuffix(log[0].path, tc.path) {
				t.Fatalf("requests = %+v, want one to %s", log, tc.path)
			}
			if log[0].body["keep_open"] != true {
				t.Fatalf("keep_open = %v, want true", log[0].body["keep_open"])
			}
		})
	}
}

func TestCommentKeepOpenOmittedWhenUnset(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{"id":"c1","ticket_id":"ALPHA-1","body":"ok","response":{"outcome":"completed","respondent":"human:owner"}}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	args := []string{"comment", "ALPHA-1", "--body", "ok", "--response", "completed", "--respondent", "human:owner", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}
	if rc := Run(args, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("comment rc=%d stderr=%s", rc, stderr.String())
	}
	if _, ok := log[0].body["keep_open"]; ok {
		t.Fatalf("body has keep_open without --keep-open: %v", log[0].body)
	}
}

func TestCommentKeepOpenRequiresResponse(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdComment([]string{"ALPHA-1", "--body", "ok", "--keep-open", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, nil, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--keep-open requires --response") {
		t.Fatalf("err = %v, want --keep-open requires --response", err)
	}
	if len(log) != 0 {
		t.Fatalf("hub was called despite invalid flags: %+v", log)
	}
}

func TestAttentionHumanQueryAndOrder(t *testing.T) {
	var log []captured
	reply := `{"needs_you":[{"id":"ALPHA-2","display_id":"ALPHA-2","title":"second","status":"open","priority":"urgent","kind":"task"},` +
		`{"id":"ALPHA-1","display_id":"ALPHA-1","title":"first","status":"open","priority":"urgent","kind":"task"}]}`
	ts := fakeHub(t, http.StatusOK, reply, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"attention", "--human", "--project", "alpha", "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("attention rc=%d stderr=%s", rc, stderr.String())
	}
	if len(log) != 1 || log[0].path != "/v1/attention" || !strings.Contains(log[0].rawQuery, "human=1") || !strings.Contains(log[0].rawQuery, "project=alpha") {
		t.Fatalf("request = %+v, want GET /v1/attention?human=1&project=alpha", log)
	}
	if strings.Contains(log[0].rawQuery, "for=") {
		t.Fatalf("query has for=: %q", log[0].rawQuery)
	}
	out := stdout.String()
	if strings.Index(out, "ALPHA-2") > strings.Index(out, "ALPHA-1") {
		t.Fatalf("output reordered the server order:\n%s", out)
	}
}

func TestAttentionHumanSkewIsNotFallenBack(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusNotFound, "404 page not found", &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	rc := Run([]string{"attention", "--human", "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("rc = 0, want failure on skew")
	}
	if len(log) != 1 {
		t.Fatalf("requests = %+v, want exactly one", log)
	}
	if !strings.Contains(stderr.String(), "version skew") {
		t.Fatalf("stderr = %q, want version-skew error", stderr.String())
	}
}

func TestListRequestsAndSelfFiledQuery(t *testing.T) {
	var log []captured
	reply := `{"tickets":[{"id":"ALPHA-3","display_id":"ALPHA-3","title":"r","status":"open","kind":"task","priority":"high"}]}`
	ts := fakeHub(t, http.StatusOK, reply, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"list", "--requests", "--self-filed", "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("list rc=%d stderr=%s", rc, stderr.String())
	}
	if !strings.Contains(log[0].rawQuery, "requests=1") || !strings.Contains(log[0].rawQuery, "self_filed=1") {
		t.Fatalf("query = %q, want requests=1 and self_filed=1", log[0].rawQuery)
	}
}

func TestListSelfFiledRequiresRequests(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{"tickets":[]}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdList([]string{"--self-filed", "--url", ts.URL, "--token", "t"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "--self-filed requires --requests") {
		t.Fatalf("err = %v, want --self-filed requires --requests", err)
	}
	if len(log) != 0 {
		t.Fatalf("hub was called: %+v", log)
	}
}

func TestListOrdinaryCallUnchanged(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{"tickets":[]}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if err := cmdList([]string{"--url", ts.URL, "--token", "t"}, &stdout, &stderr); err != nil {
		t.Fatalf("list: %v", err)
	}
	if strings.Contains(log[0].rawQuery, "requests") || strings.Contains(log[0].rawQuery, "self_filed") {
		t.Fatalf("ordinary list sent request params: %q", log[0].rawQuery)
	}
}

func TestUpdateHumanRankFlagsAndBodies(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{"display_id":"ALPHA-1","status":"open"}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if err := cmdUpdate([]string{"ALPHA-1", "--human-rank", "5", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("update rank: %v", err)
	}
	if got, ok := log[0].body["human_rank"].(float64); !ok || got != 5 {
		t.Fatalf("human_rank = %v, want 5", log[0].body["human_rank"])
	}
	log = nil
	if err := cmdUpdate([]string{"ALPHA-1", "--clear-human-rank", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("update clear: %v", err)
	}
	if v, ok := log[0].body["human_rank"]; !ok || v != nil {
		t.Fatalf("human_rank = %v (present=%v), want explicit null", v, ok)
	}
}

func TestUpdateHumanRankMutuallyExclusive(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdUpdate([]string{"ALPHA-1", "--human-rank", "1", "--clear-human-rank", "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("err = %v, want mutual exclusion error", err)
	}
	if len(log) != 0 {
		t.Fatalf("hub was called: %+v", log)
	}
}

func TestUpdateOmitsHumanRankWhenUnset(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusOK, `{"display_id":"ALPHA-1","status":"open"}`, &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if err := cmdUpdate([]string{"ALPHA-1", "--priority", "high", "--url", ts.URL, "--token", "t", "--as", "project:alpha/agent"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, ok := log[0].body["human_rank"]; ok {
		t.Fatalf("ordinary update sent human_rank: %v", log[0].body)
	}
}

func TestListRequestsSkewIsNotFallenBack(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusNotFound, "404 page not found", &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdList([]string{"--requests", "--url", ts.URL, "--token", "t"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "version skew") {
		t.Fatalf("err = %v, want version-skew error", err)
	}
	if len(log) != 1 {
		t.Fatalf("requests = %+v, want exactly one", log)
	}
}

func TestListOrdinaryNotFoundUnchanged(t *testing.T) {
	var log []captured
	ts := fakeHub(t, http.StatusNotFound, "404 page not found", &log)
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	err := cmdList([]string{"--url", ts.URL, "--token", "t"}, &stdout, &stderr)
	if err == nil || strings.Contains(err.Error(), "version skew") {
		t.Fatalf("err = %v, want raw ordinary list error", err)
	}
	if len(log) != 1 {
		t.Fatalf("requests = %+v, want exactly one", log)
	}
}

func TestUpdateRankRejectedBeforeDuplicateOf(t *testing.T) {
	for _, extra := range [][]string{
		{"--human-rank", "1", "--clear-human-rank"},
		{"--human-rank", "1"},
		{"--clear-human-rank"},
	} {
		var log []captured
		ts := fakeHub(t, http.StatusOK, `{}`, &log)
		var stdout, stderr bytes.Buffer
		args := append([]string{"ALPHA-1", "--duplicate-of", "ALPHA-2"}, extra...)
		args = append(args, "--url", ts.URL, "--token", "t")
		err := cmdUpdate(args, strings.NewReader(""), &stdout, &stderr)
		ts.Close()
		if err == nil {
			t.Fatalf("args %v: err = nil, want rejection", extra)
		}
		if len(log) != 0 {
			t.Fatalf("args %v: hub was called: %+v", extra, log)
		}
	}
}
