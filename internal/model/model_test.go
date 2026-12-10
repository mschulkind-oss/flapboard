package model

import (
	"strings"
	"testing"
	"time"
)

func TestParseTicketID(t *testing.T) {
	tests := []struct {
		in        string
		canonical string
		prefix    string
		num       int
		wantErr   bool
	}{
		{"TILLR-14", "TILLR-14", "TILLR", 14, false},
		{"tillr-14", "TILLR-14", "TILLR", 14, false},
		{"TILLR-14-sse-reconnect-drops", "TILLR-14", "TILLR", 14, false},
		{"tillr-14-anything-here", "TILLR-14", "TILLR", 14, false},
		{"YOLO-JAIL-7-port-forward-bug", "YOLO-JAIL-7", "YOLO-JAIL", 7, false},
		{"yolo-jail-7", "YOLO-JAIL-7", "YOLO-JAIL", 7, false},
		{"TILLR-0", "", "", 0, true},
		{"not-an-id", "", "", 0, true},
		{"123-456", "", "", 0, true},
	}

	for _, tc := range tests {
		got, prefix, num, err := ParseTicketID(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseTicketID(%q) expected error, got %q", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseTicketID(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.canonical || prefix != tc.prefix || num != tc.num {
			t.Errorf("ParseTicketID(%q) = (%q, %q, %d), want (%q, %q, %d)",
				tc.in, got, prefix, num, tc.canonical, tc.prefix, tc.num)
		}
	}
}

func TestSlugify(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"SSE reconnect drops buffered events!", "sse-reconnect-drops-buffered-events"},
		{"A very long title with way more than five words in it", "a-very-long-title"},
		{"   ", "ticket"},
		{"Fix: `go:embed` path on Linux/macOS", "fix-go-embed-path"},
	}

	for _, tc := range tests {
		if got := Slugify(tc.in); got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSlugifyForProjectAndWordBoundaries(t *testing.T) {
	if got := SlugifyForProject("yolo-jail: Named execution environments (virtualenvs)", "yolo-jail"); got != "named-execution-environments" {
		t.Errorf("SlugifyForProject = %q, want %q", got, "named-execution-environments")
	}
	if got := Slugify("very longwordthatexceedsboundary anotherword"); got != "very-longwordthatexceedsboundary" {
		t.Errorf("Slugify word boundary = %q, want %q", got, "very-longwordthatexceedsboundary")
	}
	if got := SlugifyExplicit("speed-up-pick-open-and-pick-close"); got != "speed-up-pick-open-and-pick-close" {
		t.Errorf("SlugifyExplicit preserved = %q, want speed-up-pick-open-and-pick-close", got)
	}
	if got := SlugifyExplicit("mise-shims-exposed-without-global-versions"); got != "mise-shims-exposed-without-global-versions" {
		t.Errorf("SlugifyExplicit preserved = %q, want mise-shims-exposed-without-global-versions", got)
	}
	// When an explicit slug exceeds the 64-char cap, trailing stopwords like "and" are trimmed cleanly.
	if got := SlugifyExplicit("one-two-three-four-five-six-seven-eight-nine-and-ten-eleven-twelve"); strings.HasSuffix(got, "-and") {
		t.Errorf("SlugifyExplicit left dangling stopword: %q", got)
	}
}

func TestValidateProjectSlug(t *testing.T) {
	for _, valid := range []string{"tillr", "yolo-jail", "v2-app"} {
		if err := ValidateProjectSlug(valid); err != nil {
			t.Errorf("ValidateProjectSlug(%q) unexpected err: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "TILLR", "123app", "bad_slug", "../escape", "a--b"} {
		if err := ValidateProjectSlug(invalid); err == nil {
			t.Errorf("ValidateProjectSlug(%q) expected error", invalid)
		}
	}
}

func TestCommentTreeAndHelpers(t *testing.T) {
	if n, ok := ParseCommentSeq("C12"); !ok || n != 12 {
		t.Fatalf("ParseCommentSeq(C12) = (%d, %v), want (12, true)", n, ok)
	}
	if _, ok := ParseCommentSeq("c0"); ok {
		t.Fatalf("ParseCommentSeq(c0) expected false")
	}
	if got := NormalizeCommentID(" C3 "); got != "c3" {
		t.Fatalf("NormalizeCommentID = %q, want c3", got)
	}
	if got := NormalizeCommentID("01JLEGACYULID"); got != "01JLEGACYULID" {
		t.Fatalf("NormalizeCommentID legacy = %q", got)
	}

	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	comments := []Comment{
		{ID: "c1", CreatedAt: base},
		{ID: "c2", ParentID: "c1", CreatedAt: base.Add(time.Minute)},
		{ID: "c3", ParentID: "c2", CreatedAt: base.Add(2 * time.Minute)},
		{ID: "c4", ParentID: "c1", CreatedAt: base.Add(3 * time.Minute)},
		{ID: "c5", ParentID: "missing", CreatedAt: base.Add(4 * time.Minute)},
	}

	roots := BuildCommentTree(comments)
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots (c1 + orphan c5), got %d", len(roots))
	}
	if roots[0].Comment.ID != "c1" || roots[0].Depth != 0 {
		t.Fatalf("root[0] = %+v", roots[0])
	}
	if len(roots[0].Children) != 2 || roots[0].Children[0].Comment.ID != "c2" || roots[0].Children[1].Comment.ID != "c4" {
		t.Fatalf("unexpected c1 children: %+v", roots[0].Children)
	}
	if len(roots[0].Children[0].Children) != 1 || roots[0].Children[0].Children[0].Comment.ID != "c3" || roots[0].Children[0].Children[0].Depth != 2 {
		t.Fatalf("unexpected c2 children: %+v", roots[0].Children[0].Children)
	}
	if got := CommentRootID(comments, "c3"); got != "c1" {
		t.Fatalf("CommentRootID(c3) = %q, want c1", got)
	}
	sub, ok := FilterCommentSubtree(comments, "C2")
	if !ok || len(sub) != 2 || sub[0].ID != "c2" || sub[1].ID != "c3" {
		t.Fatalf("FilterCommentSubtree(C2) = (%+v, %v)", sub, ok)
	}
}

func TestProjectSearchText(t *testing.T) {
	p := Project{
		Slug:        "yolo-jail",
		DisplayName: "Yolo Jail",
		Description: "Podman sandbox runner",
		Repo:        "github.com/mschulkind-oss/yolo-jail",
		Keywords:    []string{"sandbox", "containers"},
		Metadata:    map[string]string{"owner": "platform", "language": "go"},
	}
	txt := p.SearchText()
	for _, want := range []string{"yolo-jail", "Podman", "sandbox", "containers", "owner", "platform", "language", "go"} {
		if !strings.Contains(txt, want) {
			t.Errorf("SearchText() missing %q in %q", want, txt)
		}
	}
}

func TestCanonicalProject(t *testing.T) {
	cases := map[string]string{
		"project:forms-auto-qa/agent": "forms-auto-qa",
		"project:Forms-Auto-QA":       "forms-auto-qa",
		"PROJECT:tillr/worker":        "tillr",
		"human:matt":                  "",
		"agent":                       "",
		"project:":                    "",
		"project:/agent":              "",
	}
	for in, want := range cases {
		if got := CanonicalProject(in); got != want {
			t.Errorf("CanonicalProject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExtractProjectMentions(t *testing.T) {
	body := "Hey @forms-auto-qa, cc (@Beacon-CLI) and @forms-auto-qa again; email matt@example.com should be ignored, plus @yolo_jail: check this."
	got := ExtractProjectMentions(body)
	want := []string{"forms-auto-qa", "beacon-cli", "yolo_jail"}
	if len(got) != len(want) {
		t.Fatalf("ExtractProjectMentions() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ExtractProjectMentions()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestNormalizeEscapedNewlines(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "shell double-quoted markdown heading and list",
			in:   `### Problem\nFirst paragraph.\n\n### Steps\n- one\n- two`,
			want: "### Problem\nFirst paragraph.\n\n### Steps\n- one\n- two",
		},
		{
			name: "preserves literal backslash-n inside inline backticks",
			in:   "### Problem\\nUse `foo\\nbar` here.\\n\\nDone.",
			want: "### Problem\nUse `foo\\nbar` here.\n\nDone.",
		},
		{
			name: "leaves real multiline markdown untouched",
			in:   "Line 1\nContains literal \\n on line 2.",
			want: "Line 1\nContains literal \\n on line 2.",
		},
		{
			name: "preserves escaped double backslash",
			in:   `Path C:\\new\\name stays literal`,
			want: `Path C:\\new\\name stays literal`,
		},
		{
			name: "only backticked backslash-n stays unchanged",
			in:   "Single line mentioning `\\n` only.",
			want: "Single line mentioning `\\n` only.",
		},
		{
			name: "handles crlf escapes",
			in:   `Line 1\r\nLine 2`,
			want: "Line 1\nLine 2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeEscapedNewlines(tc.in); got != tc.want {
				t.Fatalf("NormalizeEscapedNewlines(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}
