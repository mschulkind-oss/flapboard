package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestReleaseEventCLIRecordsAndRefusesBeforeRequest proves `flapboard release-event` posts a tag or a
// release, refuses a missing --project, a tag without --revision, and release-only flags on a tag,
// and renders both types as one watch line.
func TestReleaseEventCLIRecordsAndRefusesBeforeRequest(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)
	rev := strings.Repeat("c", 40)

	rc, out, errOut := runCLI("release-event", "--project", "alpha", "--repository", "github.com/o/r", "--tag", "v1.0.0", "--revision", rev, "--as", "project:alpha")
	if rc != 0 {
		t.Fatalf("tag: rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(out, "tag.created v1.0.0 alpha in github.com/o/r") {
		t.Fatalf("tag output = %q", out)
	}
	rc, out, errOut = runCLI("release-event", "--project", "alpha", "--repository", "github.com/o/r", "--tag", "v1.0.0", "--release", "--name", "One", "--prerelease", "--as", "project:alpha")
	if rc != 0 {
		t.Fatalf("release: rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(out, "release.published v1.0.0 alpha in github.com/o/r") {
		t.Fatalf("release output = %q", out)
	}

	refused := [][]string{
		{"--repository", "r", "--tag", "v1", "--revision", rev},
		{"--project", "alpha", "--repository", "r", "--tag", "v1"},
		{"--project", "alpha", "--repository", "r", "--tag", "v1", "--revision", rev, "--name", "x"},
		{"--project", "alpha", "--repository", "r", "--tag", "v1", "--revision", rev, "--prerelease"},
	}
	for _, args := range refused {
		if rc, _, _ := runCLI(append([]string{"release-event"}, args...)...); rc == 0 {
			t.Fatalf("release-event %v succeeded; want refusal", args)
		}
	}
}

// TestFormatCompactEventNamesRepositoryAndTag proves watch lines name the repository and tag in place
// of the empty ticket ID, for both opt-in version types.
func TestFormatCompactEventNamesRepositoryAndTag(t *testing.T) {
	tagLine := formatCompactEvent(model.Event{
		Type: index.TagCreatedEventType, Actor: "project:tillr/agent", Seq: 52,
		Payload: map[string]any{"repository": "github.com/example/tillr", "tag": "v1.4.0", "revision": "1a2b3c4d5e6f7a8b"},
	})
	if tagLine != "github.com/example/tillr v1.4.0 · tag.created 1a2b3c4d5e6f by project:tillr/agent (seq 52)" {
		t.Fatalf("tag line = %q", tagLine)
	}
	relLine := formatCompactEvent(model.Event{
		Type: index.ReleasePublishedEventType, Actor: "project:flapboard/agent", Seq: 51,
		Payload: map[string]any{"repository": "astral-sh/uv", "tag": "0.9.1", "prerelease": true},
	})
	if relLine != "astral-sh/uv 0.9.1 · release.published (prerelease) by project:flapboard/agent (seq 51)" {
		t.Fatalf("release line = %q", relLine)
	}
}

// TestReleaseEventWatchTypeReceivesOnlyNamedRelease proves `watch --type release.published --once`
// returns the release, and a tag.created does not reach that filter.
func TestReleaseEventWatchTypeReceivesOnlyNamedRelease(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)
	rev := strings.Repeat("d", 40)
	if rc, _, e := runCLI("release-event", "--project", "alpha", "--repository", "o/r", "--tag", "v2.0.0", "--revision", rev, "--as", "project:alpha"); rc != 0 {
		t.Fatalf("tag: rc=%d err=%s", rc, e)
	}
	if rc, _, e := runCLI("release-event", "--project", "alpha", "--repository", "o/r", "--tag", "v2.0.0", "--release", "--as", "project:alpha"); rc != 0 {
		t.Fatalf("release: rc=%d err=%s", rc, e)
	}
	rc, out, errOut := runCLI("watch", "--project", "alpha", "--type", "release.published", "--since", "0", "--once", "--json")
	if rc != 0 {
		t.Fatalf("watch: rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(out, `"type":"release.published"`) || strings.Contains(out, `"type":"tag.created"`) {
		t.Fatalf("watch output = %q, want only release.published", out)
	}
}

// TestReleaseEventBareNotFoundSuggestsUpgrade proves a 404 with no error code gets the hub-upgrade hint.
func TestReleaseEventBareNotFoundSuggestsUpgrade(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.NotFound(w, nil)
	}))
	defer ts.Close()
	var o, e bytes.Buffer
	rc := Run([]string{"release-event", "--project", "alpha", "--repository", "o/r", "--tag", "v1", "--revision", strings.Repeat("e", 40), "--url", ts.URL, "--token", "tok", "--as", "project:alpha"}, strings.NewReader(""), &o, &e)
	if rc == 0 || !strings.Contains(e.String()+o.String(), "predates release events") {
		t.Fatalf("rc=%d stderr=%q, want upgrade hint", rc, e.String())
	}
}
