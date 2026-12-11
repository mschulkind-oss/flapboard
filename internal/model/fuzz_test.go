package model

import (
	"strings"
	"testing"
)

func FuzzParseTicketID(f *testing.F) {
	seeds := []string{
		"",
		"TILLR-14",
		"tillr-14",
		"TILLR-14-sse-reconnect-drops",
		"FLAPBOARD-1-hello-world",
		"INBOX-999",
		"A-1",
		"a-0",
		"NO_HYPHEN",
		"123-456",
		"PROJ-abc",
		"PROJ--1",
		"PROJ-1-",
		"---",
		"\x00\xff",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		canonical, prefix, num, err := ParseTicketID(raw)
		if err != nil {
			return
		}
		if canonical == "" || prefix == "" || num <= 0 {
			t.Fatalf("ParseTicketID(%q) returned invalid tuple (%q, %q, %d)", raw, canonical, prefix, num)
		}
		c2, p2, n2, err2 := ParseTicketID(canonical)
		if err2 != nil {
			t.Fatalf("re-parse canonical %q failed: %v", canonical, err2)
		}
		if c2 != canonical || p2 != prefix || n2 != num {
			t.Fatalf("re-parse mismatch: got (%q, %q, %d), want (%q, %q, %d)", c2, p2, n2, canonical, prefix, num)
		}
	})
}

func FuzzNormalizeAndValidateTopic(f *testing.F) {
	seeds := []string{
		"",
		"cli",
		"  CLI / UX  ",
		"@tillr @flapboard",
		"line1\\nline2\\\\n",
		"c1",
		"C42",
		"c0",
		"not-a-comment",
		"../../etc/passwd",
		strings.Repeat("a", 200),
		"\x00\t\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		norm := NormalizeTopic(raw)
		if v, err := ValidateTopic(raw); err == nil {
			if v == "" || v != norm {
				t.Fatalf("ValidateTopic(%q) = %q, NormalizeTopic = %q", raw, v, norm)
			}
			v2, err2 := ValidateTopic(v)
			if err2 != nil || v2 != v {
				t.Fatalf("ValidateTopic not idempotent on %q: (%q, %v)", v, v2, err2)
			}
		}
		_ = ExtractProjectMentions(raw)
		_ = NormalizeEscapedNewlines(raw)
		cid := NormalizeCommentID(raw)
		_, _ = ParseCommentSeq(cid)
	})
}
