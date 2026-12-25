package model

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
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
	for _, valid := range []string{"tillr", "yolo-jail", "v2-app", "3d", "3d-printing", "2fa-service", "foo-2b", "123app"} {
		if err := ValidateProjectSlug(valid); err != nil {
			t.Errorf("ValidateProjectSlug(%q) unexpected err: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "TILLR", "FOO", "2026", "foo-2", "123-456", "-foo", "foo-", "bad_slug", "foo_bar", "../escape", "a--b", "foo--bar"} {
		if err := ValidateProjectSlug(invalid); err == nil {
			t.Errorf("ValidateProjectSlug(%q) expected error", invalid)
		}
	}
}

func TestParseTicketIDDigitLeadingSegments(t *testing.T) {
	cases := []struct {
		raw        string
		wantID     string
		wantPrefix string
		wantNum    int
	}{
		{"3D-1", "3D-1", "3D", 1},
		{"3D-PRINTING-14-fix-bed", "3D-PRINTING-14", "3D-PRINTING", 14},
		{"2FA-SERVICE-2", "2FA-SERVICE-2", "2FA-SERVICE", 2},
		{"FOO-2B-14-phase-2-cleanup", "FOO-2B-14", "FOO-2B", 14},
	}
	for _, tc := range cases {
		id, prefix, num, err := ParseTicketID(tc.raw)
		if err != nil {
			t.Errorf("ParseTicketID(%q) unexpected err: %v", tc.raw, err)
			continue
		}
		if id != tc.wantID || prefix != tc.wantPrefix || num != tc.wantNum {
			t.Errorf("ParseTicketID(%q) = (%q, %q, %d), want (%q, %q, %d)", tc.raw, id, prefix, num, tc.wantID, tc.wantPrefix, tc.wantNum)
		}
	}
	for _, invalid := range []string{"2026-14", "123-456"} {
		if _, _, _, err := ParseTicketID(invalid); err == nil {
			t.Errorf("ParseTicketID(%q) expected error", invalid)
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

func TestPausedStatusValidationAndTerminality(t *testing.T) {
	if !IsValidStatusForType(BoardTypeManaged, "paused") {
		t.Fatalf("expected IsValidStatusForType(managed, paused) == true")
	}
	if IsTerminalStatusForType(BoardTypeManaged, "paused") {
		t.Fatalf("expected IsTerminalStatusForType(managed, paused) == false")
	}
	if !IsValidStatus("paused") {
		t.Fatalf("expected IsValidStatus(paused) == true")
	}
	if IsValidStatusForType(BoardTypeExternal, "paused") {
		t.Fatalf("expected IsValidStatusForType(external, paused) == false")
	}
	bt, ok := LookupBoardType(BoardTypeManaged)
	if !ok {
		t.Fatalf("LookupBoardType(managed) failed")
	}
	wantTerminal := []string{"resolved", "closed", "wontfix"}
	if !slices.Equal(bt.TerminalStatuses, wantTerminal) {
		t.Fatalf("TerminalStatuses = %v, want %v", bt.TerminalStatuses, wantTerminal)
	}
}

func TestTicketLifecycleFieldsOmitEmptyAndRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	base := Ticket{
		ID:        "TILLR-1",
		Slug:      "survey",
		Project:   "tillr",
		Kind:      "discussion",
		Title:     "Survey",
		Status:    "in_progress",
		Priority:  "normal",
		Reporter:  "project:tillr/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}

	rawYAML, err := yaml.Marshal(base)
	if err != nil {
		t.Fatalf("yaml.Marshal(base): %v", err)
	}
	for _, key := range []string{"draft:", "excluded_targets:", "follow_up_of:", "survey_pinged_at:", "target_pinged_at:"} {
		if strings.Contains(string(rawYAML), key) {
			t.Fatalf("expected %q to be omitted from zero-value YAML:\n%s", key, string(rawYAML))
		}
	}

	rawJSON, err := json.Marshal(base)
	if err != nil {
		t.Fatalf("json.Marshal(base): %v", err)
	}
	for _, key := range []string{`"draft"`, `"excluded_targets"`, `"follow_up_of"`, `"survey_pinged_at"`, `"target_pinged_at"`} {
		if strings.Contains(string(rawJSON), key) {
			t.Fatalf("expected %s to be omitted from zero-value JSON:\n%s", key, string(rawJSON))
		}
	}

	var fromLegacyYAML Ticket
	if err := yaml.Unmarshal(rawYAML, &fromLegacyYAML); err != nil {
		t.Fatalf("yaml.Unmarshal legacy: %v", err)
	}
	if fromLegacyYAML.Draft || len(fromLegacyYAML.ExcludedTargets) != 0 || fromLegacyYAML.FollowUpOf != "" || fromLegacyYAML.SurveyPingedAt != nil || len(fromLegacyYAML.TargetPingedAt) != 0 {
		t.Fatalf("expected zero lifecycle fields from legacy YAML, got %+v", fromLegacyYAML)
	}

	pingAt := now.Add(time.Hour)
	targetPingAt := now.Add(2 * time.Hour)
	populated := base
	populated.Draft = true
	populated.ExcludedTargets = []string{"mavor"}
	populated.FollowUpOf = "GOLDFISH-1"
	populated.SurveyPingedAt = &pingAt
	populated.TargetPingedAt = map[string]time.Time{"flapboard": targetPingAt}

	popYAML, err := yaml.Marshal(populated)
	if err != nil {
		t.Fatalf("yaml.Marshal(populated): %v", err)
	}
	var roundYAML Ticket
	if err := yaml.Unmarshal(popYAML, &roundYAML); err != nil {
		t.Fatalf("yaml.Unmarshal(populated): %v", err)
	}
	if !roundYAML.Draft || !slices.Equal(roundYAML.ExcludedTargets, []string{"mavor"}) || roundYAML.FollowUpOf != "GOLDFISH-1" || roundYAML.SurveyPingedAt == nil || !roundYAML.SurveyPingedAt.Equal(pingAt) || !roundYAML.TargetPingedAt["flapboard"].Equal(targetPingAt) {
		t.Fatalf("YAML round-trip mismatch: got %+v", roundYAML)
	}

	popJSON, err := json.Marshal(populated)
	if err != nil {
		t.Fatalf("json.Marshal(populated): %v", err)
	}
	var roundJSON Ticket
	if err := json.Unmarshal(popJSON, &roundJSON); err != nil {
		t.Fatalf("json.Unmarshal(populated): %v", err)
	}
	if !roundJSON.Draft || !slices.Equal(roundJSON.ExcludedTargets, []string{"mavor"}) || roundJSON.FollowUpOf != "GOLDFISH-1" || roundJSON.SurveyPingedAt == nil || !roundJSON.SurveyPingedAt.Equal(pingAt) || !roundJSON.TargetPingedAt["flapboard"].Equal(targetPingAt) {
		t.Fatalf("JSON round-trip mismatch: got %+v", roundJSON)
	}
}

func TestComputeSurveyStatusExcludedAndReping(t *testing.T) {
	created := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	surveyPing := created.Add(2 * time.Hour)
	targetPing := created.Add(4 * time.Hour)

	tk := Ticket{
		ID:              "GOLDFISH-2",
		Targets:         []string{"alpha", "beta", "gamma", "delta", "epsilon"},
		ExcludedTargets: []string{" Gamma ", "EPSILON"},
		CreatedAt:       created,
		SurveyPingedAt:  &surveyPing,
		TargetPingedAt: map[string]time.Time{
			"delta": targetPing,
		},
		AckedBy: map[string]string{
			// Acked before surveyPing -> stale, becomes Pending.
			"beta": created.Add(time.Hour).Format(time.RFC3339Nano),
			// Acked at surveyPing -> valid against surveyPing, no target ping -> Acked.
			"gamma": surveyPing.Format(time.RFC3339Nano),
			// Acked after surveyPing but before delta's targetPing -> stale, becomes Pending.
			"delta": created.Add(3 * time.Hour).Format(time.RFC3339Nano),
			// Acked after surveyPing (and no targetPing) -> Acked.
			"epsilon": created.Add(3 * time.Hour).Format(time.RFC3339Nano),
		},
	}
	// Put an explicit acked target without targetPing that is NOT excluded.
	tk.Targets = append(tk.Targets, "zeta")
	tk.AckedBy["zeta"] = created.Add(3 * time.Hour).Format(time.RFC3339Nano)

	comments := []Comment{
		{Author: "project:alpha/agent", CreatedAt: created.Add(30 * time.Minute)},
		// Excluded target with a comment still goes to Skipped.
		{Author: "project:epsilon/agent", CreatedAt: created.Add(30 * time.Minute)},
	}

	got := ComputeSurveyStatus(tk, comments)
	if got == nil {
		t.Fatalf("expected non-nil SurveyStatus")
	}
	if !slices.Equal(got.Responded, []string{"alpha"}) {
		t.Fatalf("Responded = %v, want [alpha]", got.Responded)
	}
	if !slices.Equal(got.Acked, []string{"zeta"}) {
		t.Fatalf("Acked = %v, want [zeta]", got.Acked)
	}
	if !slices.Equal(got.Pending, []string{"beta", "delta"}) {
		t.Fatalf("Pending = %v, want [beta delta]", got.Pending)
	}
	if !slices.Equal(got.Skipped, []string{"gamma", "epsilon"}) {
		t.Fatalf("Skipped = %v, want [gamma epsilon]", got.Skipped)
	}

	// Now ack delta at targetPing -> moves from Pending to Acked.
	tk.AckedBy["delta"] = targetPing.Format(time.RFC3339Nano)
	got2 := ComputeSurveyStatus(tk, comments)
	if !slices.Equal(got2.Acked, []string{"delta", "zeta"}) {
		t.Fatalf("Acked after targetPing ack = %v, want [delta zeta]", got2.Acked)
	}
	if !slices.Equal(got2.Pending, []string{"beta"}) {
		t.Fatalf("Pending after targetPing ack = %v, want [beta]", got2.Pending)
	}

	// Verify SurveyStatus.Skipped omitempty in JSON when empty.
	noSkipJSON, err := json.Marshal(&SurveyStatus{Responded: []string{}, Acked: []string{}, Pending: []string{}})
	if err != nil {
		t.Fatalf("json.Marshal(SurveyStatus): %v", err)
	}
	if strings.Contains(string(noSkipJSON), `"skipped"`) {
		t.Fatalf("expected skipped to be omitted when empty: %s", string(noSkipJSON))
	}
}

func TestProvenanceDefaultsAndRoundTrip(t *testing.T) {
	tests := []struct {
		prov string
		want string
	}{
		{"github:owner/repo", TrustUntrusted},
		{"github:issue", TrustUntrusted},
		{"email:inbound", TrustUntrusted},
		{"human", TrustTrusted},
		{"human:matt", TrustTrusted},
		{"local:agent", TrustPeer},
		{"project:tillr/agent", TrustPeer},
		{"", ""},
	}
	for _, tc := range tests {
		if got := DefaultTrustForProvenance(tc.prov); got != tc.want {
			t.Errorf("DefaultTrustForProvenance(%q) = %q, want %q", tc.prov, got, tc.want)
		}
	}

	ghTicket := Ticket{
		ID:             "T-1",
		Project:        "p",
		Reporter:       "github-sync",
		ExternalRef:    &ExternalRef{Adapter: "github", Key: "o/r#1"},
		Provenance:     "github:o/r",
		LifecycleState: LifecycleQuarantined,
	}
	if ghTicket.EffectiveTrust() != TrustUntrusted {
		t.Fatalf("EffectiveTrust = %q, want untrusted", ghTicket.EffectiveTrust())
	}
	if ghTicket.EffectiveSensitivity() != SensitivityPublic {
		t.Fatalf("EffectiveSensitivity = %q, want public", ghTicket.EffectiveSensitivity())
	}
	if !ghTicket.IsQuarantined() {
		t.Fatalf("expected IsQuarantined() = true")
	}

	peerTicket := Ticket{ID: "T-2", Project: "p", Reporter: "project:tillr/agent"}
	if peerTicket.EffectiveTrust() != TrustPeer || peerTicket.EffectiveSensitivity() != SensitivityInternal {
		t.Fatalf("peer defaults = trust:%q sensitivity:%q", peerTicket.EffectiveTrust(), peerTicket.EffectiveSensitivity())
	}

	// Backwards-compatible YAML/JSON omitempty when provenance fields are unset.
	plainBytes, err := yaml.Marshal(peerTicket)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"provenance:", "trust:", "sensitivity:", "source_ref:", "lifecycle_state:"} {
		if strings.Contains(string(plainBytes), forbidden) {
			t.Fatalf("expected omitempty for %s in YAML:\n%s", forbidden, string(plainBytes))
		}
	}

	// Round-trip when set.
	ghTicket.Trust = TrustUntrusted
	ghTicket.Sensitivity = SensitivityPublic
	ghTicket.SourceRef = "o/r#1"
	rawYAML, err := yaml.Marshal(ghTicket)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Ticket
	if err := yaml.Unmarshal(rawYAML, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Provenance != "github:o/r" || decoded.Trust != TrustUntrusted || decoded.Sensitivity != SensitivityPublic || decoded.SourceRef != "o/r#1" || decoded.LifecycleState != LifecycleQuarantined {
		t.Fatalf("YAML round-trip mismatch: %+v", decoded)
	}

	rawJSON, err := json.Marshal(Comment{
		ID: "c1", TicketID: "T-1", Author: "github:alice",
		Provenance: "github:o/r", Trust: TrustUntrusted, Sensitivity: SensitivityPublic,
		SourceRef: "o/r#1", LifecycleState: LifecycleQuarantined,
	})
	if err != nil {
		t.Fatal(err)
	}
	var decComment Comment
	if err := json.Unmarshal(rawJSON, &decComment); err != nil {
		t.Fatal(err)
	}
	if decComment.Provenance != "github:o/r" || decComment.EffectiveTrust() != TrustUntrusted || !decComment.IsQuarantined() {
		t.Fatalf("Comment JSON round-trip mismatch: %+v", decComment)
	}
}

func TestBoundaryAndDocsVisibilityDefaults(t *testing.T) {
	// Zero-value Project defaults boundary to "personal" and Docs visibility to "private".
	var p Project
	if got := p.EffectiveBoundary(); got != BoundaryPersonal {
		t.Fatalf("Project{}.EffectiveBoundary() = %q, want %q", got, BoundaryPersonal)
	}
	if got := p.Docs.EffectiveDefaultVisibility(); got != VisibilityPrivate {
		t.Fatalf("nil Project.Docs.EffectiveDefaultVisibility() = %q, want %q", got, VisibilityPrivate)
	}

	// Whitespace/case normalization and extensible custom boundary values.
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"", BoundaryPersonal},
		{"   ", BoundaryPersonal},
		{"OSS", BoundaryOSS},
		{" Work ", BoundaryWork},
		{"family", BoundaryFamily},
		{"custom-team", "custom-team"},
	} {
		proj := Project{Slug: "demo", Boundary: tc.raw}
		if got := proj.EffectiveBoundary(); got != tc.want {
			t.Errorf("Boundary %q -> %q, want %q", tc.raw, got, tc.want)
		}
	}

	// NormalizeVisibility fails closed to "private" for empty or unknown values.
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"", VisibilityPrivate},
		{"  ", VisibilityPrivate},
		{"unknown", VisibilityPrivate},
		{"internal", VisibilityPrivate},
		{"PUBLIC", VisibilityPublic},
		{" peers ", VisibilityPeers},
		{"private", VisibilityPrivate},
	} {
		if got := NormalizeVisibility(tc.raw); got != tc.want {
			t.Errorf("NormalizeVisibility(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	// ProjectDocsConfig YAML round-trip and omitempty backwards compatibility.
	plainProj := Project{Slug: "legacy", CreatedAt: time.Now().UTC()}
	plainBytes, err := yaml.Marshal(plainProj)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainBytes), "boundary:") || strings.Contains(string(plainBytes), "docs:") {
		t.Fatalf("expected omitempty for boundary and docs in YAML:\n%s", string(plainBytes))
	}

	configured := Project{
		Slug:     "flapboard",
		Boundary: BoundaryOSS,
		Docs: &ProjectDocsConfig{
			Roadmap: "docs/roadmap.md",
			Paths:   []string{"docs/guides/*.md"},
			Rules: []DocVisibilityRule{
				{Pattern: "docs/guides/*.md", Visibility: VisibilityPublic, Audience: []string{"oss", "agents"}},
				{Pattern: "docs/design/secret.md"},
			},
		},
	}
	rawYAML, err := yaml.Marshal(configured)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Project
	if err := yaml.Unmarshal(rawYAML, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.EffectiveBoundary() != BoundaryOSS {
		t.Fatalf("decoded boundary = %q, want %q", decoded.EffectiveBoundary(), BoundaryOSS)
	}
	if decoded.Docs.EffectiveDefaultVisibility() != VisibilityPrivate {
		t.Fatalf("decoded docs default visibility = %q, want %q", decoded.Docs.EffectiveDefaultVisibility(), VisibilityPrivate)
	}
	vis, aud := decoded.Docs.EffectiveVisibilityForPath("docs/guides/intro.md")
	if vis != VisibilityPublic || !slices.Equal(aud, []string{"oss", "agents"}) {
		t.Fatalf("EffectiveVisibilityForPath(intro) = (%q, %v), want (%q, [oss agents])", vis, aud, VisibilityPublic)
	}
	visSecret, _ := decoded.Docs.EffectiveVisibilityForPath("docs/design/secret.md")
	if visSecret != VisibilityPrivate {
		t.Fatalf("omitted rule visibility should fail closed to private, got %q", visSecret)
	}
	visOther, _ := decoded.Docs.EffectiveVisibilityForPath("docs/unlisted.md")
	if visOther != VisibilityPrivate {
		t.Fatalf("unmatched path should fail closed to private, got %q", visOther)
	}
	if KindRoadmap != "roadmap" {
		t.Fatalf("KindRoadmap = %q, want roadmap", KindRoadmap)
	}
}

func TestExternalRefPRFieldsYAMLRoundTrip(t *testing.T) {
	ref := ExternalRef{
		Adapter:   "github",
		Kind:      "pr",
		Key:       "owner/repo#42",
		URL:       "https://github.com/owner/repo/pull/42",
		State:     "open",
		HeadSHA:   "deadbeef1234567890",
		CISHA:     "deadbeef1234567890",
		Direction: PRDirectionIncoming,
	}
	raw, err := yaml.Marshal(ref)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got ExternalRef
	if err := yaml.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.HeadSHA != ref.HeadSHA || got.CISHA != ref.CISHA || got.Direction != ref.Direction {
		t.Fatalf("round-trip mismatch: got=%+v want=%+v", got, ref)
	}
}

func TestDefaultKindsIncludesPR(t *testing.T) {
	if !slices.Contains(DefaultKinds, "pr") {
		t.Fatalf("DefaultKinds = %v, want \"pr\" included", DefaultKinds)
	}
}

func TestPRActionValidation(t *testing.T) {
	valid := PRAction{
		TicketID:    "PROJ-1",
		Type:        PRActionMerge,
		HeadSHA:     "abc1234",
		MergeMethod: "squash",
		CreatedBy:   "agent:reviewer",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid merge action rejected: %v", err)
	}

	// Reject empty head_sha on SHA-pinned actions.
	for _, typ := range []string{PRActionReply, PRActionReview, PRActionMerge, PRActionClose, PRActionApproveCI} {
		a := PRAction{TicketID: "PROJ-1", Type: typ}
		if err := a.Validate(); err == nil {
			t.Fatalf("expected error for empty head_sha on %q", typ)
		}
	}

	// create_pr is not SHA-pinned.
	createPR := PRAction{
		TicketID:   "PROJ-1",
		Type:       PRActionCreatePR,
		Title:      "feat: add thing",
		HeadBranch: "feat/thing",
		BaseBranch: "main",
	}
	if err := createPR.Validate(); err != nil {
		t.Fatalf("valid create_pr rejected: %v", err)
	}

	// Reject invalid merge strategy.
	badMerge := PRAction{
		TicketID:    "PROJ-1",
		Type:        PRActionMerge,
		HeadSHA:     "abc1234",
		MergeMethod: "fast-forward",
	}
	if err := badMerge.Validate(); err == nil {
		t.Fatal("expected error for invalid merge_method")
	}
}

func TestNormalizeRepoKeyAndAssignOrdinals(t *testing.T) {
	if got := NormalizeRepoPath("./docs/design/../design/scoped.md"); got != "docs/design/scoped.md" {
		t.Fatalf("NormalizeRepoPath = %q, want docs/design/scoped.md", got)
	}
	if got := NormalizeRepoPath("../outside.md"); got != "" {
		t.Fatalf("NormalizeRepoPath traversal = %q, want empty", got)
	}
	if got := NormalizeRepoKey("docs/roadmap.md", "Now", "Add Roadmap Sync", "docs/design/scoped.md"); got != "docs/design/scoped.md" {
		t.Fatalf("doc-backed NormalizeRepoKey = %q, want docs/design/scoped.md", got)
	}
	if got := NormalizeRepoKey("docs/roadmap.md", "Phase 1: Core", "Add Snapshot Diff!", ""); got != "docs/roadmap.md#phase-1-core/add-snapshot-diff" {
		t.Fatalf("heading-backed NormalizeRepoKey = %q", got)
	}

	entries, warnings := AssignRoadmapRepoKeys([]RoadmapEntry{
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Duplicate Item"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Duplicate Item"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Duplicate Item"},
	})
	if len(entries) != 3 {
		t.Fatalf("len(entries) = %d, want 3", len(entries))
	}
	wantKeys := []string{
		"docs/roadmap.md#now/duplicate-item",
		"docs/roadmap.md#now/duplicate-item-2",
		"docs/roadmap.md#now/duplicate-item-3",
	}
	for i, want := range wantKeys {
		if entries[i].RepoKey != want {
			t.Errorf("entries[%d].RepoKey = %q, want %q", i, entries[i].RepoKey, want)
		}
		if entries[i].Visibility != VisibilityPrivate {
			t.Errorf("entries[%d].Visibility = %q, want private", i, entries[i].Visibility)
		}
	}
	if len(warnings) != 2 {
		t.Fatalf("len(warnings) = %d, want 2 (%v)", len(warnings), warnings)
	}
}

func TestProjectEffectiveVisibilityFailsClosed(t *testing.T) {
	cases := []struct {
		name string
		p    Project
		want string
	}{
		{"unconfigured fails closed", Project{Slug: "alpha"}, VisibilityPrivate},
		{"explicit public", Project{Slug: "alpha", Visibility: "public"}, VisibilityPublic},
		{"unknown tier fails closed", Project{Slug: "alpha", Visibility: "bogus"}, VisibilityPrivate},
		{"docs default used", Project{Slug: "alpha", Docs: &ProjectDocsConfig{DefaultVisibility: "peers"}}, VisibilityPeers},
		{"explicit beats docs default", Project{Slug: "alpha", Visibility: "private", Docs: &ProjectDocsConfig{DefaultVisibility: "public"}}, VisibilityPrivate},
	}
	for _, c := range cases {
		if got := c.p.EffectiveVisibility(); got != c.want {
			t.Errorf("%s: EffectiveVisibility() = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBridgeConstants(t *testing.T) {
	if BridgeDirectionPush != "push" || BridgeDirectionPull != "pull" || BridgeDirectionBidirectional != "bidirectional" {
		t.Fatal("bridge direction constants changed")
	}
	if BridgeTrustSame != "same_trust" || BridgeTrustCross != "cross_trust" {
		t.Fatal("bridge trust constants changed")
	}
	if BridgeOutboxPending != "pending" || BridgeOutboxPublished != "published" ||
		BridgeOutboxFailed != "failed" || BridgeOutboxRejected != "rejected" {
		t.Fatal("bridge outbox status constants changed")
	}
}

func sampleBridgeOutboxItem() BridgeOutboxItem {
	ts := time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC)
	reviewed := ts.Add(time.Hour)
	return BridgeOutboxItem{
		ID:          "BO-7",
		Bridge:      "family",
		Direction:   BridgeDirectionPush,
		PayloadHash: "sha256:abc123",
		Payload: BridgeSyncPayload{
			Bridge: "family",
			Tickets: []BridgeTicketPayload{{
				RemoteID:       "DEMO-3",
				OriginTicketID: "FAM-9",
				Project:        "demo",
				Kind:           "task",
				Title:          "Groceries",
				Body:           "milk",
				Status:         "open",
				Priority:       "high",
				Labels:         []string{"home"},
				Topics:         []string{"errands"},
				Reporter:       "human:hayley",
				Visibility:     "public",
				AudienceTags:   []string{"family"},
				SourceRef:      "bridge:family:DEMO-3",
				CreatedAt:      ts,
				UpdatedAt:      ts,
				Comments: []BridgeCommentPayload{{
					RemoteID:   "DEMO-3/c1",
					Author:     "agent:x",
					Body:       "done",
					Visibility: "public",
					CreatedAt:  ts,
				}},
			}},
		},
		Status:     BridgeOutboxFailed,
		LastError:  "connection refused",
		ReviewedBy: "human:cookie",
		ReviewedAt: &reviewed,
		CreatedAt:  ts,
		UpdatedAt:  reviewed,
	}
}

func TestBridgeOutboxItemYAMLRoundTrip(t *testing.T) {
	want := sampleBridgeOutboxItem()
	raw, err := yaml.Marshal(want)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	var got BridgeOutboxItem
	if err := yaml.Unmarshal(raw, &got); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("yaml round-trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestBridgeSyncPayloadJSONRoundTrip(t *testing.T) {
	want := sampleBridgeOutboxItem().Payload
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var got BridgeSyncPayload
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("json round-trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestBridgeApplyResultJSONRoundTrip(t *testing.T) {
	want := BridgeApplyResult{Bridge: "family", TicketsCreated: 2, TicketsUpdated: 1, CommentsAdded: 3, Held: 1, Skipped: 4, Errors: []string{"bad ticket"}}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var got BridgeApplyResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip mismatch: got %+v want %+v", got, want)
	}
}

func TestValidateResponseOutcomeTable(t *testing.T) {
	ok := map[[2]string]bool{
		{RequestTypeDecision, OutcomeAnswered}:         true,
		{RequestTypeApproval, OutcomeGranted}:          true,
		{RequestTypeApproval, OutcomeRefused}:          true,
		{RequestTypeApproval, OutcomeChangesRequested}: true,
		{RequestTypeAction, OutcomeCompleted}:          true,
		{RequestTypeAction, OutcomeDeclined}:           true,
		{RequestTypeAction, OutcomeAnswered}:           false,
		{RequestTypeAction, OutcomeGranted}:            false,
		{RequestTypeAction, OutcomeRefused}:            false,
		{RequestTypeAction, OutcomeChangesRequested}:   false,
		{RequestTypeDecision, OutcomeCompleted}:        false,
		{RequestTypeDecision, OutcomeDeclined}:         false,
		{RequestTypeApproval, OutcomeCompleted}:        false,
		{RequestTypeApproval, OutcomeDeclined}:         false,
		{RequestTypeDecision, OutcomeGranted}:          false,
		{RequestTypeDecision, OutcomeRefused}:          false,
		{RequestTypeDecision, OutcomeChangesRequested}: false,
		{RequestTypeApproval, OutcomeAnswered}:         false,
		{RequestTypeApproval, "bogus"}:                 false,
		{"question", OutcomeAnswered}:                  false,
	}
	for k, want := range ok {
		err := ValidateResponseOutcome(k[0], k[1])
		if (err == nil) != want {
			t.Errorf("ValidateResponseOutcome(%q,%q) err=%v, want ok=%v", k[0], k[1], err, want)
		}
	}
	if err := ValidateRequestType("decision"); err != nil {
		t.Errorf("decision rejected: %v", err)
	}
	if err := ValidateRequestType("approval"); err != nil {
		t.Errorf("approval rejected: %v", err)
	}
	if err := ValidateRequestType("action"); err != nil {
		t.Errorf("action rejected: %v", err)
	}
	if err := ValidateRequestType("personal"); err == nil {
		t.Error("unknown type accepted")
	}
}

func TestRequestFulfilled(t *testing.T) {
	cases := []struct {
		typ, outcome string
		want         bool
	}{
		{RequestTypeDecision, OutcomeAnswered, true},
		{RequestTypeApproval, OutcomeGranted, true},
		{RequestTypeApproval, OutcomeRefused, false},
		{RequestTypeApproval, OutcomeChangesRequested, false},
		{RequestTypeApproval, "", false},
		{RequestTypeDecision, "", false},
		{RequestTypeAction, OutcomeCompleted, true},
		{RequestTypeAction, OutcomeDeclined, false},
		{RequestTypeAction, "", false},
		{RequestTypeDecision, OutcomeCompleted, false},
		{RequestTypeApproval, OutcomeDeclined, false},
	}
	for _, c := range cases {
		if got := RequestFulfilled(c.typ, c.outcome); got != c.want {
			t.Errorf("RequestFulfilled(%s,%s)=%v want %v", c.typ, c.outcome, got, c.want)
		}
	}
}

func TestLatestRequestOutcomeOrdersBySequence(t *testing.T) {
	same := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	comments := []Comment{
		{ID: "c9", CreatedAt: same, Response: &RequestResponse{Outcome: OutcomeGranted}},
		{ID: "c10", CreatedAt: same.Add(-time.Hour), Response: &RequestResponse{Outcome: OutcomeRefused}},
		{ID: "c11", CreatedAt: same.Add(time.Hour)},
	}
	if got := LatestRequestOutcome(comments); got != OutcomeRefused {
		t.Errorf("latest = %q, want refused (c10 after c9 despite earlier CreatedAt)", got)
	}
	if got := LatestRequestOutcome(nil); got != "" {
		t.Errorf("empty latest = %q", got)
	}
	noResp := []Comment{{ID: "c1"}}
	if got := LatestRequestOutcome(noResp); got != "" {
		t.Errorf("no response latest = %q", got)
	}
}

func TestSharingEffectiveRepositoriesAndSource(t *testing.T) {
	cases := []struct {
		name    string
		cfg     *SharingConfig
		repo    string
		wantRep []string
		wantSrc string
		wantInv bool
	}{
		{"repo only", nil, "owner/repo", []string{"owner/repo"}, "owner/repo", false},
		{"dedupe spelling", &SharingConfig{Repositories: []string{"https://github.com/Owner/Repo.git"}}, "owner/repo", []string{"owner/repo"}, "owner/repo", false},
		{"non-github kept", &SharingConfig{Repositories: []string{"https://git.example.com/x/y/"}}, "", []string{"https://git.example.com/x/y"}, "https://git.example.com/x/y", false},
		{"valid source wins", &SharingConfig{Repositories: []string{"acme/infra"}, RoadmapSource: "acme/infra"}, "acme/app", []string{"acme/app", "acme/infra"}, "acme/infra", false},
		{"invalid source never falls through", &SharingConfig{RoadmapSource: "not-a-repo"}, "owner/repo", []string{"owner/repo"}, "", true},
		{"source not in list", &SharingConfig{RoadmapSource: "github.com/acme/other"}, "owner/repo", []string{"owner/repo"}, "", true},
		{"all-space source is omitted", &SharingConfig{RoadmapSource: "   "}, "owner/repo", []string{"owner/repo"}, "owner/repo", false},
		{"one repository, no repo", &SharingConfig{Repositories: []string{"acme/only"}}, "", []string{"acme/only"}, "acme/only", false},
		{"two repositories, no choice", &SharingConfig{Repositories: []string{"acme/a", "acme/b"}}, "", []string{"acme/a", "acme/b"}, "", false},
		{"nil config returns repo", nil, "acme/app", []string{"acme/app"}, "acme/app", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.cfg.EffectiveRepositories(c.repo); !slices.Equal(got, c.wantRep) {
				t.Fatalf("repos = %v, want %v", got, c.wantRep)
			}
			src, inv := c.cfg.EffectiveRoadmapSource(c.repo)
			if src != c.wantSrc || inv != c.wantInv {
				t.Fatalf("source = (%q, %v), want (%q, %v)", src, inv, c.wantSrc, c.wantInv)
			}
		})
	}
}

func TestSharingAudienceErrors(t *testing.T) {
	cfg := &SharingConfig{RoadmapAudiences: []RoadmapAudience{
		{Name: "family", Principals: []string{"x"}},
		{Name: "Bad Name", Principals: []string{"x"}},
		{Name: "family", Principals: []string{"y"}},
		{Name: "empty"},
	}}
	if got := cfg.AudienceErrors(); len(got) != 3 {
		t.Fatalf("want 3 errors (bad name, duplicate, empty principals), got %v", got)
	}
}

func TestCharterHashFramingAndNUL(t *testing.T) {
	ab := Charter{Title: "ab", Body: "c"}
	a := Charter{Title: "a", Body: "bc"}
	if ab.ComputeHash() == a.ComputeHash() {
		t.Fatal("title/body boundary shift must not collide")
	}
	if !strings.HasPrefix(ab.ComputeHash(), "sha256:") || len(ab.ComputeHash()) != len("sha256:")+64 {
		t.Fatalf("hash shape: %q", ab.ComputeHash())
	}
	if err := (Charter{Title: "a\x00b"}).Validate(); !errors.Is(err, ErrCharterTitleNUL) {
		t.Fatalf("NUL title: %v", err)
	}
	if err := (Charter{Title: "a", Body: "b\x00c"}).Validate(); err != nil {
		t.Fatalf("NUL in body must be allowed: %v", err)
	}
}

func TestNormalizeRepoRefAndAudienceName(t *testing.T) {
	if NormalizeRepoRef("   ") != "" {
		t.Fatal("blank repo must normalize to empty")
	}
	if !ValidAudienceName("family-2") || ValidAudienceName("../x") || ValidAudienceName("Bad") {
		t.Fatal("audience name validation")
	}
}

func TestDependencyDeclarationYAMLAndJSON(t *testing.T) {
	at := time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)
	tk := Ticket{ID: "A-2", Project: "a", Title: "t", DependencyDeclarations: []DependencyDeclaration{{
		Target: "A-1", Project: "a", Principal: "p", Actor: "u", DeclaredAt: at,
	}}}
	out, err := yaml.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	var back Ticket
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if len(back.DependencyDeclarations) != 1 || back.DependencyDeclarations[0].Target != "A-1" ||
		back.DependencyDeclarations[0].Principal != "p" || !back.DependencyDeclarations[0].DeclaredAt.Equal(at) {
		t.Fatalf("yaml round-trip lost declaration: %+v", back.DependencyDeclarations)
	}
	plain, err := yaml.Marshal(Ticket{ID: "A-3", Project: "a", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "dependency_declarations") {
		t.Fatalf("empty declarations must be omitted:\n%s", plain)
	}
	js, err := json.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(js), "dependency_declarations") || strings.Contains(string(js), "principal") {
		t.Fatalf("declarations leaked into JSON: %s", js)
	}
}

func TestPairAndPruneDependencyDeclarations(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	decls := []DependencyDeclaration{
		{Target: "A-2", Actor: "first", DeclaredAt: t2},
		{Target: "A-2", Actor: "dup", DeclaredAt: t1},
		{Target: "A-9", Actor: "orphan", DeclaredAt: t1},
		{Target: " A-1", Actor: "spaced", DeclaredAt: t1},
	}
	pairs := PairDependencyDeclarations([]string{"A-1", "A-2", "A-3"}, decls)
	if len(pairs) != 3 {
		t.Fatalf("want 3 pairs, got %d", len(pairs))
	}
	if pairs[0].Attribution != AttributionUnknown || pairs[0].Declaration != nil || pairs[0].Target != "A-1" {
		t.Fatalf("A-1 must be unknown (exact match only): %+v", pairs[0])
	}
	if pairs[1].Attribution != AttributionRecorded || pairs[1].Declaration == nil || pairs[1].Declaration.Actor != "first" {
		t.Fatalf("A-2 must pair with first declaration: %+v", pairs[1])
	}
	if pairs[2].Attribution != AttributionUnknown || pairs[2].Declaration != nil {
		t.Fatalf("A-3 must be unknown: %+v", pairs[2])
	}
	pruned := PruneDependencyDeclarations([]string{"A-2"}, decls)
	if len(pruned) != 1 || pruned[0].Actor != "first" {
		t.Fatalf("prune must keep first A-2 only: %+v", pruned)
	}
	if PruneDependencyDeclarations([]string{"A-7"}, decls) != nil {
		t.Fatal("prune must return nil when nothing remains")
	}
}

func TestDependencyResolver(t *testing.T) {
	r := NewDependencyResolver([]DependencyTicketNode{
		{ID: "A-1", Aliases: []string{"A-10", "a-10", "B-5"}},
		{ID: "A-2", Aliases: []string{"B-5"}},
		{ID: "C-3", Aliases: []string{"OLD-7"}},
		{ID: "C-4", Aliases: []string{"OLD-7", "OLD-7"}},
	})
	cases := []struct {
		raw    string
		target string
		status DependencyResolution
		key    string
	}{
		{"A-1", "A-1", ResolutionResolved, "A-1"},
		{" a-1-slugged-title ", "A-1", ResolutionResolved, "A-1"},
		{"A-10", "A-1", ResolutionResolved, "A-10"},
		{"b-5", "", ResolutionAmbiguous, "B-5"},
		{"OLD-7", "", ResolutionAmbiguous, "OLD-7"},
		{"Z-9", "", ResolutionDangling, "Z-9"},
		{"not a ref", "", ResolutionDangling, "not a ref"},
		{"  ", "", ResolutionDangling, ""},
	}
	for _, c := range cases {
		target, status, key := r.Resolve(c.raw)
		if target != c.target || status != c.status || key != c.key {
			t.Errorf("Resolve(%q) = (%q,%q,%q), want (%q,%q,%q)", c.raw, target, status, key, c.target, c.status, c.key)
		}
	}
	// canonical ID beats an alias held by another ticket
	r2 := NewDependencyResolver([]DependencyTicketNode{{ID: "A-1"}, {ID: "A-2", Aliases: []string{"A-1"}}})
	if target, status, _ := r2.Resolve("A-1"); target != "A-1" || status != ResolutionResolved {
		t.Fatalf("canonical must win, got %q %q", target, status)
	}
	var nilResolver *DependencyResolver
	if _, status, key := nilResolver.Resolve("A-4"); status != ResolutionDangling || key != "A-4" {
		t.Fatalf("nil resolver must be empty: %q %q", status, key)
	}
}

func TestComputeDependencyLinks(t *testing.T) {
	early := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	late := early.Add(time.Hour)
	r := NewDependencyResolver([]DependencyTicketNode{
		{ID: "A-1", Aliases: []string{"OLD-1"}},
		{ID: "A-2"},
		{ID: "B-3", Aliases: []string{"OLD-9"}},
		{ID: "B-4", Aliases: []string{"OLD-9"}},
	})

	// Two references to one target collapse; earliest declared_at wins.
	links := ComputeDependencyLinks([]string{"OLD-1", "A-1"}, []DependencyDeclaration{
		{Target: "OLD-1", Actor: "late", DeclaredAt: late},
		{Target: "A-1", Actor: "early", DeclaredAt: early},
	}, r)
	if len(links) != 1 || links[0].DependsOnID != "A-1" || links[0].Declaration == nil || links[0].Declaration.Actor != "early" || links[0].Attribution != AttributionRecorded {
		t.Fatalf("earliest declaration must win: %+v", links)
	}

	// Tie goes to depends_on order; undeclared does not overwrite declared.
	links = ComputeDependencyLinks([]string{"A-2", "OLD-1", "A-1"}, []DependencyDeclaration{
		{Target: "A-1", Actor: "second", DeclaredAt: early},
		{Target: "OLD-1", Actor: "first", DeclaredAt: early},
	}, r)
	if len(links) != 2 || links[0].DependsOnID != "A-2" || links[0].Attribution != AttributionUnknown || links[0].Declaration != nil {
		t.Fatalf("undeclared A-2 first: %+v", links)
	}
	if links[1].DependsOnID != "A-1" || links[1].Declaration == nil || links[1].Declaration.Actor != "first" {
		t.Fatalf("tie must go to earlier depends_on entry: %+v", links)
	}

	// Dangling and ambiguous rows use canonical/trimmed keys and are retained.
	links = ComputeDependencyLinks([]string{" z-1 ", "OLD-9", "OLD-9"}, nil, r)
	if len(links) != 2 || links[0].DependsOnID != "Z-1" || links[0].Resolution != ResolutionDangling ||
		links[1].DependsOnID != "OLD-9" || links[1].Resolution != ResolutionAmbiguous {
		t.Fatalf("dangling/ambiguous rows: %+v", links)
	}

	// Legacy self-loop is retained, including when named by alias and canonical ID.
	links = ComputeDependencyLinks([]string{"A-1", "OLD-1"}, nil, r)
	if len(links) != 1 || links[0].DependsOnID != "A-1" || links[0].Resolution != ResolutionResolved {
		t.Fatalf("self-loop must be retained once: %+v", links)
	}
	// Whitespace-only entries are skipped; nil resolver is tolerated.
	if got := ComputeDependencyLinks([]string{" "}, nil, nil); len(got) != 0 {
		t.Fatalf("blank entries must be skipped: %+v", got)
	}
}

func TestStatusFulfillmentClassification(t *testing.T) {
	fulfilled := &HumanRequest{Type: RequestTypeDecision, LatestOutcome: OutcomeAnswered}
	unfulfilled := &HumanRequest{Type: RequestTypeDecision, LatestOutcome: ""}
	cases := []struct {
		status string
		req    *HumanRequest
		want   string
	}{
		{"resolved", nil, FulfillmentFulfilled},
		{"resolved", fulfilled, FulfillmentFulfilled},
		{"resolved", unfulfilled, FulfillmentUnconfirmed},
		{"wontfix", nil, FulfillmentDeclined},
		{"dismissed", nil, FulfillmentDeclined},
		{"closed", nil, FulfillmentUnconfirmed},
		{"upstreamed", nil, FulfillmentUnconfirmed},
		{"open", nil, FulfillmentOutstanding},
		{"triaged", nil, FulfillmentOutstanding},
		{"in_progress", nil, FulfillmentOutstanding},
		{"needs_info", nil, FulfillmentOutstanding},
		{"paused", nil, FulfillmentOutstanding},
		{"", nil, FulfillmentUnknown},
		{"bogus", nil, FulfillmentUnknown},
	}
	for _, c := range cases {
		if got := StatusFulfillment(c.status, c.req); got != c.want {
			t.Errorf("StatusFulfillment(%q) = %q, want %q", c.status, got, c.want)
		}
	}
	if got := DependencyFulfillment(Ticket{Status: "resolved", Request: unfulfilled}); got != FulfillmentUnconfirmed {
		t.Errorf("DependencyFulfillment = %q", got)
	}
}

func TestNormalizeLifecycleTransitions(t *testing.T) {
	got, err := NormalizeLifecycleTransitions([]string{" Fulfill", "decline", "fulfilled", "CLOSING"})
	if err != nil || !reflect.DeepEqual(got, []string{TransitionClosed, TransitionDeclined, TransitionFulfilled}) {
		t.Fatalf("normalize = %v, %v", got, err)
	}
	got, err = NormalizeLifecycleTransitions([]string{"started", "*"})
	if err != nil || !reflect.DeepEqual(got, []string{TransitionAll}) {
		t.Fatalf("all collapse = %v, %v", got, err)
	}
	if _, err := NormalizeLifecycleTransitions(nil); err == nil {
		t.Fatal("empty input must fail")
	}
	if _, err := NormalizeLifecycleTransitions([]string{"explode"}); err == nil {
		t.Fatal("unknown transition must fail")
	}
	// Every entry is validated before "all" collapses the list, in either order.
	for _, in := range [][]string{{"all", "invalid"}, {"invalid", "all"}} {
		if _, err := NormalizeLifecycleTransitions(in); err == nil {
			t.Fatalf("NormalizeLifecycleTransitions(%v) must reject the unknown entry", in)
		}
	}
}

func TestClassifyLifecycleTransitions(t *testing.T) {
	fulfilled := &HumanRequest{Type: RequestTypeDecision, LatestOutcome: OutcomeAnswered}
	cases := []struct {
		old, new string
		oldReq   *HumanRequest
		want     []string
	}{
		{"resolved", "in_progress", fulfilled, []string{TransitionReopened, TransitionStarted}},
		{"open", "closed", nil, []string{TransitionClosed}},
		{"wontfix", "dismissed", nil, nil},
		{"closed", "upstreamed", nil, nil},
		{"open", "triaged", nil, nil},
		{"open", "open", nil, nil},
		{"open", "wontfix", nil, []string{TransitionDeclined}},
		{"open", "resolved", nil, []string{TransitionFulfilled}},
		{"open", "paused", nil, []string{TransitionPaused}},
	}
	for _, c := range cases {
		if got := ClassifyLifecycleTransitions(c.old, c.new, c.oldReq, nil); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Classify(%s->%s) = %v, want %v", c.old, c.new, got, c.want)
		}
	}
	if !LifecycleSubscriptionMatches([]string{TransitionAll}, nil, true) {
		t.Error("all must match any status change")
	}
	if LifecycleSubscriptionMatches([]string{TransitionAll}, nil, false) {
		t.Error("all must not match without a change")
	}
	if !LifecycleSubscriptionMatches([]string{TransitionDeclined}, []string{TransitionDeclined}, true) {
		t.Error("intersection must match")
	}
}

func TestTicketGraphCompletenessOnlyAtTopLevel(t *testing.T) {
	raw, err := json.Marshal(TicketGraph{RootID: "A-1", Scope: "visible", Complete: true, IncompleteReasons: []string{}, Nodes: []GraphNode{{ID: "A-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	if top["complete"] != true || top["incomplete_reasons"] == nil {
		t.Fatalf("top-level graph must carry complete and incomplete_reasons: %s", raw)
	}
	nodeRaw, err := json.Marshal(GraphNode{ID: "A-1"})
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal(nodeRaw, &node); err != nil {
		t.Fatal(err)
	}
	if _, ok := node["complete"]; ok {
		t.Fatalf("node must not carry complete: %s", nodeRaw)
	}
	if _, ok := node["incomplete_reasons"]; ok {
		t.Fatalf("node must not carry incomplete_reasons: %s", nodeRaw)
	}
}

func TestSharingPublicRoadmapErrors(t *testing.T) {
	var nilCfg *SharingConfig
	if errs := nilCfg.PublicRoadmapErrors(); len(errs) != 0 {
		t.Fatalf("nil config errors = %v", errs)
	}
	if errs := (&SharingConfig{}).PublicRoadmapErrors(); len(errs) != 0 {
		t.Fatalf("absent block errors = %v", errs)
	}
	retrieveOnly := &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Retrieve: true}}
	if errs := retrieveOnly.PublicRoadmapErrors(); len(errs) != 1 {
		t.Fatalf("retrieve without enabled errors = %v, want one", errs)
	}
	badPath := &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: true, Path: "../x.md"}}
	if errs := badPath.PublicRoadmapErrors(); len(errs) != 1 {
		t.Fatalf("traversal path errors = %v, want one", errs)
	}
	ok := &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: true, Retrieve: true, Path: "docs/roadmap.md"}}
	if errs := ok.PublicRoadmapErrors(); len(errs) != 0 {
		t.Fatalf("valid config errors = %v", errs)
	}
}

func TestDecideRequestTransition(t *testing.T) {
	cases := []struct {
		typ, outcome string
		keepOpen     bool
		wantStatus   string
		wantChanged  bool
		wantErr      bool
	}{
		{RequestTypeDecision, OutcomeAnswered, false, "resolved", true, false},
		{RequestTypeApproval, OutcomeGranted, false, "resolved", true, false},
		{RequestTypeAction, OutcomeCompleted, false, "resolved", true, false},
		{RequestTypeApproval, OutcomeRefused, false, "wontfix", true, false},
		{RequestTypeAction, OutcomeDeclined, false, "wontfix", true, false},
		{RequestTypeApproval, OutcomeChangesRequested, false, "", false, false},
		{RequestTypeAction, OutcomeCompleted, true, "", false, false},
		{RequestTypeDecision, OutcomeAnswered, true, "", false, false},
		{RequestTypeAction, OutcomeDeclined, true, "", false, false},
		// keepOpen must not bless an invalid pair.
		{RequestTypeAction, OutcomeAnswered, true, "", false, true},
		{RequestTypeDecision, OutcomeCompleted, true, "", false, true},
		{RequestTypeApproval, OutcomeDeclined, false, "", false, true},
		{"question", OutcomeAnswered, false, "", false, true},
		{RequestTypeAction, "bogus", false, "", false, true},
	}
	for _, c := range cases {
		status, changed, err := DecideRequestTransition(c.typ, c.outcome, c.keepOpen)
		if (err != nil) != c.wantErr {
			t.Errorf("DecideRequestTransition(%s,%s,%v) err=%v wantErr=%v", c.typ, c.outcome, c.keepOpen, err, c.wantErr)
			continue
		}
		if status != c.wantStatus || changed != c.wantChanged {
			t.Errorf("DecideRequestTransition(%s,%s,%v)=(%q,%v) want (%q,%v)", c.typ, c.outcome, c.keepOpen, status, changed, c.wantStatus, c.wantChanged)
		}
	}
}
