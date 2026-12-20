package hub

import (
	"errors"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

const versionRev = "5555555555555555555555555555555555555555"

// TestRecordVersionMarkerWritesOneEventWithoutTicket proves a tag and a release are logged with the
// normalized payload, source, and no ticket, and that a reindex-visible row keeps its type.
func TestRecordVersionMarkerWritesOneEventWithoutTicket(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	tagEv, err := h.RecordVersionMarker(VersionMarkerInput{
		Type: index.TagCreatedEventType, Project: "Alpha", Repository: " github.com/o/r ",
		Tag: "refs/tags/v1.2.0", Revision: strings.ToUpper(versionRev), Source: VersionSourcePost, Actor: "project:alpha",
	})
	if err != nil {
		t.Fatalf("tag: %v", err)
	}
	if tagEv.Type != index.TagCreatedEventType || tagEv.Project != "alpha" || tagEv.TicketID != "" {
		t.Fatalf("tag event = %+v, want project-level tag.created", tagEv)
	}
	if tagEv.Payload["tag"] != "v1.2.0" || tagEv.Payload["repository"] != "github.com/o/r" || tagEv.Payload["revision"] != versionRev || tagEv.Payload["source"] != VersionSourcePost {
		t.Fatalf("tag payload = %+v", tagEv.Payload)
	}
	relEv, err := h.RecordVersionMarker(VersionMarkerInput{
		Type: index.ReleasePublishedEventType, Project: "alpha", Repository: "o/r", Tag: "v1.2.0",
		Name: " Release 1.2 ", URL: "https://example.com/r", Prerelease: true, HasPrerelease: true,
		Source: VersionSourceGitHub, Actor: "project:alpha",
	})
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if relEv.Payload["name"] != "Release 1.2" || relEv.Payload["prerelease"] != true || relEv.Payload["source"] != VersionSourceGitHub {
		t.Fatalf("release payload = %+v", relEv.Payload)
	}
	if _, ok := relEv.Payload["revision"]; ok {
		t.Fatalf("release without revision must omit it: %+v", relEv.Payload)
	}
	events, err := idx.EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType, index.ReleasePublishedEventType}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("got %d version events, want 2", len(events))
	}
}

// TestRecordVersionMarkerRefusals proves each refusal named in the design returns ErrInvalidReleaseEvent.
func TestRecordVersionMarkerRefusals(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	base := func() VersionMarkerInput {
		return VersionMarkerInput{Type: index.TagCreatedEventType, Project: "alpha", Repository: "o/r", Tag: "v1", Revision: versionRev, Source: VersionSourcePost}
	}
	cases := map[string]func(*VersionMarkerInput){
		"branch ref as tag":       func(in *VersionMarkerInput) { in.Tag = "refs/heads/main" },
		"empty tag":               func(in *VersionMarkerInput) { in.Tag = "refs/tags/" },
		"tag with space":          func(in *VersionMarkerInput) { in.Tag = "v1 2" },
		"name on tag":             func(in *VersionMarkerInput) { in.Name = "x" },
		"explicit null name":      func(in *VersionMarkerInput) { in.HasName = true },
		"url on tag":              func(in *VersionMarkerInput) { in.URL = "https://e.com" },
		"explicit prerelease":     func(in *VersionMarkerInput) { in.HasPrerelease = true },
		"missing revision":        func(in *VersionMarkerInput) { in.Revision = "" },
		"zero revision":           func(in *VersionMarkerInput) { in.Revision = strings.Repeat("0", 40) },
		"bad revision":            func(in *VersionMarkerInput) { in.Revision = "xyz" },
		"invalid source":          func(in *VersionMarkerInput) { in.Source = "webhook" },
		"traversal slug":          func(in *VersionMarkerInput) { in.Project = "../other" },
		"inbox":                   func(in *VersionMarkerInput) { in.Project = model.InboxProject },
		"unknown type":            func(in *VersionMarkerInput) { in.Type = "branch.updated" },
		"non-http url on release": func(in *VersionMarkerInput) { in.Type = index.ReleasePublishedEventType; in.URL = "ftp://e.com" },
		"unicode space in tag":    func(in *VersionMarkerInput) { in.Tag = "v1\u00a0x" },
		"control char in tag":     func(in *VersionMarkerInput) { in.Tag = "v1\u0085x" },
		"null url on tag":         func(in *VersionMarkerInput) { in.HasURL = true },
		"all-zero 64 revision":    func(in *VersionMarkerInput) { in.Revision = strings.Repeat("0", 64) },
	}
	for name, mutate := range cases {
		in := base()
		mutate(&in)
		if _, err := h.RecordVersionMarker(in); !errors.Is(err, ErrInvalidReleaseEvent) {
			t.Fatalf("%s: err = %v, want ErrInvalidReleaseEvent", name, err)
		}
	}
	if _, err := h.RecordVersionMarker(VersionMarkerInput{Type: index.ReleasePublishedEventType, Project: "alpha", Repository: "o/r", Tag: "v1", URL: "https://e.com/x", Source: VersionSourcePost}); err != nil {
		t.Fatalf("valid release refused: %v", err)
	}
	if _, err := h.RecordVersionMarker(VersionMarkerInput{Type: index.ReleasePublishedEventType, Project: "ghost", Repository: "o/r", Tag: "v1", Source: VersionSourcePost}); err == nil {
		t.Fatalf("unadopted project accepted")
	}
}

// TestRecordVersionMarkerAccepts64CharRevision proves a SHA-256 commit id is accepted on a tag.
func TestRecordVersionMarkerAccepts64CharRevision(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	rev64 := strings.Repeat("a", 64)
	ev, err := h.RecordVersionMarker(VersionMarkerInput{Type: index.TagCreatedEventType, Project: "alpha", Repository: "o/r", Tag: "v2", Revision: rev64, Source: VersionSourcePost})
	if err != nil || ev.Payload["revision"] != rev64 {
		t.Fatalf("64-char revision: ev=%+v err=%v", ev.Payload, err)
	}
}

// TestRecordVersionMarkerReindexLeavesNoRowsOrTickets proves version markers write no ticket and no
// Markdown, and that a reindex removes their rows because the events log is ephemeral.
func TestRecordVersionMarkerReindexLeavesNoRowsOrTickets(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	before, err := h.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	for i, typ := range []string{index.TagCreatedEventType, index.ReleasePublishedEventType} {
		if _, err := h.RecordVersionMarker(VersionMarkerInput{Type: typ, Project: "alpha", Repository: "o/r", Tag: "v" + string(rune('1'+i)), Revision: versionRev, Source: VersionSourcePost}); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
	}
	if rows, _ := idx.EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType, index.ReleasePublishedEventType}}); len(rows) != 2 {
		t.Fatalf("before reindex: %d version rows, want 2", len(rows))
	}
	after, err := h.ListTickets(index.ListFilter{})
	if err != nil || len(after) != len(before) {
		t.Fatalf("tickets before=%d after=%d err=%v", len(before), len(after), err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if rows, _ := idx.EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType, index.ReleasePublishedEventType}}); len(rows) != 0 {
		t.Fatalf("after reindex: %d version rows, want 0", len(rows))
	}
}
