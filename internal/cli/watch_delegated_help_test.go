package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestWatchHelpKeepsRearmingAndDelegatedGuidance(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"watch", "--help"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("watch --help exit=%d stderr=%s", code, errBuf.String())
	}
	help := out.String() + errBuf.String()
	for _, want := range []string{
		"Re-arming --once:",
		"--cursor-file <path> from turn 1",
		"flapboard defer <ID> --revision <token> --ttl <dur>",
		"no --skip-pending or premature ack",
		"flapboard watch --ticket <ID> --grace <dur> --once --json",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("watch --help missing %q:\n%s", want, help)
		}
	}
}
