package gate

import (
	"encoding/json"
	"os"
	"testing"
)

func TestGoChecksReadsCoverage(t *testing.T) {
	for _, name := range []string{"go-check", "go-heavy"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("checks/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var check struct {
				Reads []string `json:"reads"`
			}
			if err := json.Unmarshal(data, &check); err != nil {
				t.Fatal(err)
			}
			reads := map[string]bool{}
			for _, path := range check.Reads {
				reads[path] = true
			}
			for _, path := range []string{"cmd/", "internal/", "tools/", "web/", "go.mod", "go.sum", "Justfile", "scripts/", ".github/workflows/", ".goreleaser.yaml"} {
				if !reads[path] {
					t.Errorf("%s does not read %s", name, path)
				}
			}
			if name == "go-heavy" {
				for _, path := range []string{"frontend/", "package.json", "package-lock.json", "Procfile", ".waykeeper.toml"} {
					if !reads[path] {
						t.Errorf("%s does not read %s", name, path)
					}
				}
			}
		})
	}
}
