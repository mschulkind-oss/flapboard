package model

import "testing"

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
		{"A very long title with way more than five words in it", "a-very-long-title-with"},
		{"   ", "ticket"},
		{"Fix: `go:embed` path on Linux/macOS", "fix-go-embed-path-on"},
	}

	for _, tc := range tests {
		if got := Slugify(tc.in); got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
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
