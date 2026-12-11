package web

import (
	"github.com/mschulkind-oss/flapboard/internal/model"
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

func mentionCtx() LinkContext {
	return LinkContext{ProjectDirectory: BuildProjectDirectory([]model.ProjectSummary{
		{Project: model.Project{Slug: "tillr", DisplayName: "Tillr", Topics: []string{"loop"}}, OpenCount: 2, TotalCount: 5},
		{Project: model.Project{Slug: "curl", Type: model.BoardTypeExternal}},
	})}
}

func TestLinkifyHTML_ProjectMentions(t *testing.T) {
	ctx := mentionCtx()
	got := LinkifyHTML("<p>ping @tillr, and @CURL.</p>", ctx)
	for _, want := range []string{
		`<a class="auto-link link-mention project-ref" href="/?project=tillr" data-project-slug="tillr">@tillr</a>,`,
		`href="/sidings?project=curl" data-project-slug="curl">@CURL</a>.`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, in := range []string{
		"<p>mail a@tillr.com now</p>",
		"<p>@unknown stays</p>",
		"<p><code>@tillr</code></p>",
		"<pre>@tillr</pre>",
	} {
		if out := LinkifyHTML(in, ctx); strings.Contains(out, "link-mention") {
			t.Errorf("unexpected mention link in %s -> %s", in, out)
		}
	}
}

func TestProjectLinkAndActorLink(t *testing.T) {
	ctx := mentionCtx()
	if got := string(ctx.ActorLink("project:tillr/agent", "tillr", "label")); !strings.Contains(got, `data-project-slug="tillr"`) || !strings.Contains(got, `data-actor="project:tillr/agent"`) || !strings.Contains(got, `href="/?project=tillr"`) {
		t.Errorf("actor link = %s", got)
	}
	if got := string(ctx.ActorLink("human:matt", "", "label")); strings.Contains(got, "<a") {
		t.Errorf("human actor linked: %s", got)
	}
	if got := string(ctx.ProjectLink("nope", "@nope", "x", "")); strings.Contains(got, "<a") {
		t.Errorf("unknown slug linked: %s", got)
	}
	info := ctx.ProjectDirectory["tillr"]
	if info.Type != "Concourse" || info.OpenCount != 2 || info.TotalCount != 5 || info.DisplayName != "Tillr" {
		t.Errorf("info = %+v", info)
	}
	if ctx.ProjectDirectory["curl"].Type != "Siding" {
		t.Errorf("curl type = %q", ctx.ProjectDirectory["curl"].Type)
	}
}

func TestLinkifyHTML_MentionDoesNotSuppressIDsOrUnicodeLead(t *testing.T) {
	ctx := mentionCtx()
	ctx.KnownProjects = map[string]bool{"TILLR": true}
	if out := LinkifyHTML("<p>see @TILLR-14 now</p>", ctx); !strings.Contains(out, "TILLR-14</a>") || strings.Contains(out, "link-mention") {
		t.Errorf("ticket ID after @ not linked: %s", out)
	}
	if out := LinkifyHTML("<p>a @tillr and b—@tillr</p>", ctx); strings.Count(out, "link-mention") != 2 {
		t.Errorf("mention after non-ASCII lead not linked: %s", out)
	}
}
