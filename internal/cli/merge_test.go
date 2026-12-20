package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCLIMergeAndDuplicateOfOutputs(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)

	// Create canonical target + three duplicate source tickets.
	rc, out, errOut := runCLI("file", "--project", "alpha", "--kind", "bug", "--title", "Canonical merge target bug", "--force", "--as", "project:alpha/agent")
	if rc != 0 {
		t.Fatalf("file target: rc=%d err=%s", rc, errOut)
	}
	targetDisp := strings.TrimSpace(out)
	targetID := strings.SplitN(targetDisp, "-", 3)[0] + "-" + strings.SplitN(targetDisp, "-", 3)[1]

	fileDup := func(title, actor string) string {
		t.Helper()
		rc, out, errOut := runCLI("file", "--project", "alpha", "--kind", "bug", "--title", title, "--force", "--as", actor)
		if rc != 0 {
			t.Fatalf("file dup %q: rc=%d err=%s", title, rc, errOut)
		}
		return strings.TrimSpace(out)
	}
	src1 := fileDup("Duplicate one merge bug", "project:repo-one/agent")
	src2 := fileDup("Duplicate two merge bug", "project:repo-two/agent")
	src3 := fileDup("Duplicate three merge bug", "project:repo-three/agent")

	// 1. Multi-source `flapboard merge <src1> <src2> --into <target>`.
	rc, out, errOut = runCLI("merge", src1, src2, "--into", targetID, "--reason", "clustered root cause", "--as", "project:alpha/agent")
	if rc != 0 {
		t.Fatalf("merge multi: rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(out, src1+" -> duplicate of "+targetDisp) || !strings.Contains(out, src2+" -> duplicate of "+targetDisp) {
		t.Fatalf("merge output unexpected:\n%s", out)
	}

	// 2. Convenience alias `flapboard update <src3> --duplicate-of <target> --json`.
	rc, out, errOut = runCLI("update", src3, "--duplicate-of", targetID, "--as", "project:alpha/agent", "--json")
	if rc != 0 {
		t.Fatalf("update --duplicate-of: rc=%d err=%s", rc, errOut)
	}
	var updResp struct {
		Source struct {
			Status      string `json:"status"`
			DuplicateOf string `json:"duplicate_of"`
		} `json:"source"`
	}
	if err := json.Unmarshal([]byte(out), &updResp); err != nil {
		t.Fatalf("decode update --duplicate-of json: %v\n%s", err, out)
	}
	if updResp.Source.Status != "closed" || updResp.Source.DuplicateOf != targetID {
		t.Fatalf("update --duplicate-of source = %+v, want closed / %s", updResp.Source, targetID)
	}

	// 3. `show` exposes duplicate_of in text and JSON.
	rc, out, errOut = runCLI("show", src1)
	if rc != 0 || !strings.Contains(out, "Duplicate: "+targetID) {
		t.Fatalf("show text missing Duplicate line (rc=%d err=%s):\n%s", rc, errOut, out)
	}
	rc, out, errOut = runCLI("show", src1, "--json")
	if rc != 0 || !strings.Contains(out, `"duplicate_of": "`+targetID+`"`) {
		t.Fatalf("show json missing duplicate_of (rc=%d err=%s):\n%s", rc, errOut, out)
	}

	// 4. `list` exposes duplicate_of in text and JSON.
	rc, out, errOut = runCLI("list", "--project", "alpha")
	if rc != 0 || !strings.Contains(out, "[duplicate of "+targetID+"]") {
		t.Fatalf("list text missing duplicate badge (rc=%d err=%s):\n%s", rc, errOut, out)
	}
	rc, out, errOut = runCLI("list", "--project", "alpha", "--json")
	if rc != 0 || !strings.Contains(out, `"duplicate_of": "`+targetID+`"`) {
		t.Fatalf("list json missing duplicate_of (rc=%d err=%s):\n%s", rc, errOut, out)
	}

	// 5. `search` exposes duplicate_of in text and JSON.
	rc, out, errOut = runCLI("search", "Duplicate", "--project", "alpha")
	if rc != 0 || !strings.Contains(out, "[duplicate of "+targetID+"]") {
		t.Fatalf("search text missing duplicate badge (rc=%d err=%s):\n%s", rc, errOut, out)
	}
	rc, out, errOut = runCLI("search", "Duplicate", "--project", "alpha", "--json")
	if rc != 0 || !strings.Contains(out, `"duplicate_of": "`+targetID+`"`) {
		t.Fatalf("search json missing duplicate_of (rc=%d err=%s):\n%s", rc, errOut, out)
	}

	// 6. `graph` exposes duplicate_of in text and JSON.
	rc, out, errOut = runCLI("graph", src1)
	if rc != 0 || !strings.Contains(out, "duplicate of "+targetID) {
		t.Fatalf("graph text missing duplicate_of (rc=%d err=%s):\n%s", rc, errOut, out)
	}
	rc, out, errOut = runCLI("graph", src1, "--json")
	if rc != 0 || !strings.Contains(out, `"duplicate_of": "`+targetID+`"`) {
		t.Fatalf("graph json missing duplicate_of (rc=%d err=%s):\n%s", rc, errOut, out)
	}
}
