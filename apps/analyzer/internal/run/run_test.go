package run

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
)

const examples = "../../../../examples/incidents"

func TestReplayAndScore(t *testing.T) {
	out := t.TempDir()
	if err := Replay(context.Background(), examples, "dev", out, "rules", Options{}, io.Discard); err != nil {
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

// budgetModel answers every call with a valid diagnosis of the example's bad release.
type budgetModel struct{ calls int }

func (m *budgetModel) Ask(context.Context, string, string) (string, llm.Usage, error) {
	m.calls++
	return `{"verdict":"incident","confidence":0.8,"causes":[{"service":"cart","category":"bad_release","action":"rollback","confidence":0.8,"evidence":["ev-1"]}]}`,
		llm.Usage{InputTokens: 2000, OutputTokens: 150}, nil
}

func TestReplayWithModelAndBudget(t *testing.T) {
	m := &budgetModel{}
	var log bytes.Buffer
	out := t.TempDir()
	if err := Replay(context.Background(), examples, "dev", out, "model", Options{Model: m, MaxCalls: 5, PriceIn: 0.06, PriceOut: 0.24}, &log); err != nil {
		t.Fatal(err)
	}
	if m.calls != 1 { // the quiet example has no alert: no call is paid for it
		t.Fatalf("%d calls", m.calls)
	}
	if !strings.Contains(log.String(), "model: 1 calls, 2000 input + 150 output tokens") {
		t.Fatalf("log:\n%s", log.String())
	}
	var report bytes.Buffer
	if err := Score(examples, "dev", out, &report); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.String(), "| dev | 2 | 100.0 | 0 | 0 |") {
		t.Fatalf("report:\n%s", report.String())
	}
}
