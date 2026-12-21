package flapboard_test

import (
	"os"
	"strings"
	"testing"
)

func TestSkillSecondarySessionConvention(t *testing.T) {
	raw, err := os.ReadFile("skills/flapboard/SKILL.md")
	if err != nil {
		t.Fatalf("read skills/flapboard/SKILL.md: %v", err)
	}
	skill := string(raw)
	const heading = "#### Secondary / Design Sessions"
	idx := strings.Index(skill, heading)
	if idx < 0 {
		t.Fatalf("skills/flapboard/SKILL.md is missing %q section", heading)
	}
	section := skill[idx:]
	if end := strings.Index(section[len(heading):], "\n### "); end >= 0 {
		section = section[:len(heading)+end]
	}
	for _, want := range []string{
		"same project identity",
		"never run the broad `--for` stream",
		"flapboard watch --ticket <ID> --once --json",
		"flapboard ack <ID>",
	} {
		if !strings.Contains(section, want) {
			t.Fatalf("Secondary / Design Sessions section missing %q", want)
		}
	}
	// The convention must sit beside the primary watcher loop, not replace it.
	if idx < strings.Index(skill, "#### Independent watcher loop") {
		t.Fatalf("Secondary / Design Sessions section must follow the independent watcher loop guidance")
	}
	// No instruction may tell a secondary session to start a broad --for watch.
	for _, line := range strings.Split(skill, "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "secondary") && strings.Contains(line, "watch --for") && !strings.Contains(lower, "never") {
			t.Fatalf("contradictory secondary-session instruction: %q", line)
		}
	}
}
