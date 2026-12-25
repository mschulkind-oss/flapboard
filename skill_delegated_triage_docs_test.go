package flapboard_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const skillMaxBytes = 8192

func readDoc(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestSkillByteBudget(t *testing.T) {
	raw, err := os.ReadFile("skills/flapboard/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > skillMaxBytes {
		t.Fatalf("skills/flapboard/SKILL.md is %d bytes; limit is %d", len(raw), skillMaxBytes)
	}
}

func TestSkillReferencesResolve(t *testing.T) {
	skill := readDoc(t, "skills/flapboard/SKILL.md")
	re := regexp.MustCompile(`\]\((references/[^)\s]+)\)`)
	matches := re.FindAllStringSubmatch(skill, -1)
	if len(matches) == 0 {
		t.Fatal("SKILL.md links no references/ files")
	}
	for _, m := range matches {
		target := filepath.Join("skills/flapboard", m[1])
		if _, err := os.Stat(target); err != nil {
			t.Fatalf("SKILL.md reference %s does not resolve: %v", m[1], err)
		}
	}
}

func TestDelegatedTriageDocsSequence(t *testing.T) {
	skill := readDoc(t, "skills/flapboard/SKILL.md")
	ref := readDoc(t, "skills/flapboard/references/commands-and-conventions.md")
	for name, doc := range map[string]string{"SKILL.md": skill, "commands-and-conventions.md": ref} {
		for _, want := range []string{"--cursor-file", "flapboard defer <ID> --revision <token>", "--skip-pending"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
		if !strings.Contains(doc, "flapboard watch --ticket") || !strings.Contains(doc, "--grace") {
			t.Errorf("%s missing live-stream watch --ticket --grace alternative", name)
		}
	}
	// The short-lived worker flow must be distinguished from the live-stream flow.
	if !strings.Contains(skill, "Unlike the short-lived worker") {
		t.Error("SKILL.md must distinguish the live-stream delegate from the short-lived worker")
	}
}

func TestDelegatedTriageDocsNoDurableOrSSESuppressionClaims(t *testing.T) {
	docs := map[string]string{
		"SKILL.md":                    readDoc(t, "skills/flapboard/SKILL.md"),
		"commands-and-conventions.md": readDoc(t, "skills/flapboard/references/commands-and-conventions.md"),
	}
	banned := []string{
		"durable deferral", "deferral is durable", "deferrals are durable",
		"persisted to the ticket", "written to the ticket", "deferral suppresses live",
		"defer suppresses live", "deferral hides live", "suppresses live sse",
	}
	for name, doc := range docs {
		lower := strings.ToLower(doc)
		for _, b := range banned {
			if strings.Contains(lower, b) {
				t.Errorf("%s must not claim %q", name, b)
			}
		}
	}
	if !strings.Contains(docs["SKILL.md"], "cancels the deferral silently") {
		t.Error("SKILL.md must name the successful acknowledgement path cancelling the deferral silently")
	}
	if !strings.Contains(strings.ToLower(docs["SKILL.md"]), "ttl expiry") {
		t.Error("SKILL.md must name TTL expiry recovery")
	}
}
