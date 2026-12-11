package flapboard_test

import (
	"os"
	"strings"
	"testing"
)

func TestBriefingAndSkillBudget(t *testing.T) {
	briefing, err := os.ReadFile("briefing/flapboard.md")
	if err != nil {
		t.Fatalf("read briefing/flapboard.md: %v", err)
	}
	const maxBriefingBytes = 900
	if len(briefing) > maxBriefingBytes {
		t.Fatalf("briefing/flapboard.md is %d bytes, exceeds budget of %d bytes", len(briefing), maxBriefingBytes)
	}
	for _, forbidden := range []string{"/home/", "/ctx/", "podman", "container"} {
		if strings.Contains(strings.ToLower(string(briefing)), forbidden) {
			t.Fatalf("briefing/flapboard.md contains environment-specific term %q", forbidden)
		}
	}

	skill, err := os.ReadFile("skills/flapboard/SKILL.md")
	if err != nil {
		t.Fatalf("read skills/flapboard/SKILL.md: %v", err)
	}
	const maxSkillBytes = 8192
	if len(skill) > maxSkillBytes {
		t.Fatalf("skills/flapboard/SKILL.md is %d bytes, exceeds budget of %d bytes", len(skill), maxSkillBytes)
	}

	if _, err := os.Stat("skills/flapboard/references/commands-and-conventions.md"); err != nil {
		t.Fatalf("missing skills/flapboard/references/commands-and-conventions.md: %v", err)
	}
}
