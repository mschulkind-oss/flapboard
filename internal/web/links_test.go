package web

import (
	"strings"
	"testing"
)

func TestResolveDocURL_VantageAndGitHubFallback(t *testing.T) {
	// Without Vantage -> GitHub fallback
	ghCtx := ResolveLinkContext("yolo-jail", "github.com/mschulkind-oss/yolo-jail", nil, LinkConfig{})
	u, prov := ghCtx.DocURL("docs/design/http-sse-auth-proxy.md")
	if prov != "github" || u != "https://github.com/mschulkind-oss/yolo-jail/blob/main/docs/design/http-sse-auth-proxy.md" {
		t.Fatalf("GitHub fallback = (%q, %q)", u, prov)
	}

	// With global Vantage URL -> Vantage wins for .md docs
	vCtx := ResolveLinkContext("yolo-jail", "github.com/mschulkind-oss/yolo-jail", nil, LinkConfig{
		VantageURL: "http://127.0.0.1:4173",
	})
	u, prov = vCtx.DocURL("docs/design/http-sse-auth-proxy.md")
	if prov != "vantage" || u != "http://127.0.0.1:4173/yolo-jail/docs/design/http-sse-auth-proxy.md" {
		t.Fatalf("Vantage global = (%q, %q)", u, prov)
	}

	// With per-project Vantage URL override
	pvCtx := ResolveLinkContext("yolo-jail", "github.com/mschulkind-oss/yolo-jail", nil, LinkConfig{
		VantageURL: "http://127.0.0.1:4173",
		Projects: map[string]ProjectLinkConfig{
			"yolo-jail": {VantageURL: "http://127.0.0.1:5000/custom"},
		},
	})
	u, prov = pvCtx.DocURL("docs/plans/BACKLOG.md")
	if prov != "vantage" || u != "http://127.0.0.1:5000/custom/docs/plans/BACKLOG.md" {
		t.Fatalf("Vantage per-project = (%q, %q)", u, prov)
	}
}

func TestLinkifyHTML(t *testing.T) {
	ctx := ResolveLinkContext("yolo-jail", "github.com/mschulkind-oss/yolo-jail", nil, LinkConfig{
		VantageURL: "http://127.0.0.1:4173",
	})

	in := `<p>See <code>docs/design/http-sse-auth-proxy.md</code> (<code>9b8245d4b</code>), <code>internal/hub/hub.go</code>, and FLAPBOARD-1 in github.com/mschulkind-oss/flapboard.</p>` +
		`<pre><code>docs/ignored.md 9b8245d4b FLAPBOARD-1</code></pre>` +
		`<p><a href="https://example.com">docs/already-linked.md</a></p>`

	out := LinkifyHTML(in, ctx)

	wants := []string{
		`href="http://127.0.0.1:4173/yolo-jail/docs/design/http-sse-auth-proxy.md"`,
		`href="https://github.com/mschulkind-oss/yolo-jail/commit/9b8245d4b"`,
		`href="https://github.com/mschulkind-oss/yolo-jail/blob/main/internal/hub/hub.go"`,
		`href="/tickets/FLAPBOARD-1"`,
		`href="https://github.com/mschulkind-oss/flapboard"`,
		`<pre><code>docs/ignored.md 9b8245d4b FLAPBOARD-1</code></pre>`,
		`<a href="https://example.com">docs/already-linked.md</a>`,
	}
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("LinkifyHTML output missing %q\ngot: %s", w, out)
		}
	}
}
