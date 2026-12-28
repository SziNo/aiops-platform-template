package run

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

const examples = "../../../../examples/incidents"

func TestReplayAndScore(t *testing.T) {
	out := t.TempDir()
	if err := Replay(examples, "dev", out, "rules", io.Discard); err != nil {
		t.Fatal(err)
	}
	var report bytes.Buffer
	if err := Score(examples, "dev", out, &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), "| dev | 2 | 100.0 | 0 | 0 |") {
		t.Fatalf("report:\n%s", report.String())
	}
}

func TestMissingAnswersCountAsInvalid(t *testing.T) {
	var report bytes.Buffer
	if err := Score(examples, "dev", t.TempDir(), &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), "| dev | 2 | 0.0 | 2 | 0 |") {
		t.Fatalf("report:\n%s", report.String())
	}
}
