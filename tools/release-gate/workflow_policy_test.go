package main

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type workflowStep struct {
	Name string
	Uses string
	Run  string
	If   string
	With map[string]string
	Env  map[string]string
}
type workflowJob struct {
	Name  string
	Needs any
	Steps []workflowStep
}
type policyWorkflow struct{ Jobs map[string]workflowJob }

func loadWorkflow(t *testing.T, name string) policyWorkflow {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + name + ".yml")
	if err != nil {
		t.Fatal(err)
	}
	var w policyWorkflow
	if err := yaml.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestRequiredJobsMatchCIWorkflow(t *testing.T) {
	ci := loadWorkflow(t, "ci")
	for _, id := range []string{"check", "e2e", "macos"} {
		name := ci.Jobs[id].Name
		if jobFamily(name) != name || name == "" {
			t.Errorf("CI job %s (%q) is not required by release gate", id, name)
		}
	}
}

func TestWorkflowPolicy(t *testing.T) {
	ci := loadWorkflow(t, "ci")
	if _, ok := ci.Jobs["validate"]; !ok {
		t.Fatal("missing shared SHA validation")
	}
	for _, id := range []string{"check", "e2e", "macos"} {
		job := ci.Jobs[id]
		needs, _ := job.Needs.(string)
		if needs != "validate" {
			t.Errorf("%s must depend on SHA validation", id)
		}
		for _, step := range job.Steps {
			if strings.HasPrefix(step.Uses, "actions/checkout@") && step.With["fetch-depth"] != "0" {
				t.Errorf("%s checkout must fetch full history", id)
			}
		}
	}
	var checkRuns string
	for _, step := range ci.Jobs["check"].Steps {
		checkRuns += step.Run + "\n"
	}
	if !strings.Contains(checkRuns, "go test -race -tags bridge_only ./...") {
		t.Error("missing bridge-only race suite")
	}
	release := loadWorkflow(t, "release")
	for _, id := range []string{"update-homebrew", "dispatch-publish"} {
		steps := release.Jobs[id].Steps
		if len(steps) == 0 || steps[0].If != "github.run_attempt != 1" || !strings.Contains(steps[0].Run, "exit 1") {
			t.Errorf("%s lacks first-step rerun refusal", id)
		}
	}
	var runs string
	for _, job := range release.Jobs {
		for _, step := range job.Steps {
			runs += step.Run + "\n"
		}
	}
	for _, want := range []string{"curl -fsSL", `git show "${GITHUB_SHA}:scripts/changelog-section.sh"`, `git show "${GITHUB_SHA}:tools/writer-gate/main.go"`, `go run "$RUNNER_TEMP/writer-gate.go" -feature`, `sh "$RUNNER_TEMP/changelog-section.sh"`} {
		if !strings.Contains(runs, want) {
			t.Errorf("missing release policy %s", want)
		}
	}
	for _, forbidden := range []string{"go run ./tools/writer-gate", "sh scripts/changelog-section.sh"} {
		if strings.Contains(runs, forbidden) {
			t.Errorf("untrusted gate execution: %s", forbidden)
		}
	}
	request := loadWorkflow(t, "release-request")
	var prepare string
	for _, step := range request.Jobs["prepare-target"].Steps {
		prepare += step.Run + "\n"
	}
	for _, want := range []string{".version=${RELEASE_VERSION}", ".commit=${RELEASE_SHA}", ".dirty=false", ".buildTime=", "-trimpath", `"$RUNNER_TEMP/flapboard" version`, "twine check"} {
		if !strings.Contains(prepare, want) {
			t.Errorf("prepare-target missing %s", want)
		}
	}
}

func TestChangedYAMLParsesAndReleaseBuildStamps(t *testing.T) {
	for _, name := range []string{"ci", "release", "release-request", "hero-screenshots"} {
		loadWorkflow(t, name)
	}
	data, err := os.ReadFile("../../.goreleaser.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Builds []struct {
			Flags   []string
			Ldflags []string
		}
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Builds) == 0 {
		t.Fatal("no release builds")
	}
	for _, build := range config.Builds {
		flags := strings.Join(build.Flags, " ") + " " + strings.Join(build.Ldflags, " ")
		for _, want := range []string{"-trimpath", "internal/buildinfo.version=", "internal/buildinfo.commit=", "internal/buildinfo.dirty=false", "internal/buildinfo.buildTime="} {
			if !strings.Contains(flags, want) {
				t.Errorf("GoReleaser missing %s", want)
			}
		}
	}
	release := loadWorkflow(t, "release")
	var formula string
	for _, step := range release.Jobs["update-homebrew"].Steps {
		formula += step.Run
	}
	for _, want := range []string{"-trimpath", "internal/buildinfo.version=", "internal/buildinfo.commit=", "internal/buildinfo.dirty=false", "internal/buildinfo.buildTime="} {
		if !strings.Contains(formula, want) {
			t.Errorf("Homebrew missing %s", want)
		}
	}
	hero := loadWorkflow(t, "hero-screenshots")
	var capture string
	for _, step := range hero.Jobs["update-hero"].Steps {
		capture += step.Run
	}
	for _, want := range []string{"chromium.launch", "page.screenshot", "data-theme", "Concourse board"} {
		if !strings.Contains(capture, want) {
			t.Errorf("hero capture missing %s", want)
		}
	}
	if strings.Contains(capture, "shot-scraper") {
		t.Error("legacy shot-scraper capture remains")
	}
}
