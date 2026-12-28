package pipeline

import (
	"path/filepath"
	"testing"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/score"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/snapshot"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/truth"
)

const examples = "../../../../examples/incidents/dev"

// The examples are hand-written: a full score on them proves the pipeline runs end to end and reads every signal,
// not that it is good. That is measured on recorded collections (docs/aiops/formats.md).
func TestExamples(t *testing.T) {
	for name, want := range map[string]struct{ rules, naive float64 }{
		"shopfront-bad-release": {100, 43},
		"shopfront-quiet":       {100, 100},
	} {
		dir := filepath.Join(examples, name)
		inc, err := snapshot.Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		tr, err := truth.Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		r := Rules(inc)
		if problems := r.Diagnosis.Validate(); len(problems) > 0 {
			t.Fatalf("%s: rules gave an invalid diagnosis: %v", name, problems)
		}
		if got := score.Incident(r.Diagnosis, tr, inc.To).Points; got != want.rules {
			t.Errorf("%s: rules scored %.1f, want %.1f", name, got, want.rules)
		}
		if got := score.Incident(Naive(inc), tr, inc.To).Points; got != want.naive {
			t.Errorf("%s: naive scored %.1f, want %.1f", name, got, want.naive)
		}
	}
}

func TestEvidenceIsCitedAndExists(t *testing.T) {
	inc, err := snapshot.Read(filepath.Join(examples, "shopfront-bad-release"))
	if err != nil {
		t.Fatal(err)
	}
	r := Rules(inc)
	ids := map[string]bool{}
	for _, e := range r.Evidence {
		ids[e.ID] = true
	}
	cited := r.Diagnosis.Causes[0].Evidence
	if len(cited) == 0 {
		t.Fatal("the cause cites no evidence")
	}
	for _, id := range cited {
		if !ids[id] {
			t.Errorf("cited %s, which is not in the evidence", id)
		}
	}
}
