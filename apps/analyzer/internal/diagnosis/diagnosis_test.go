package diagnosis

import (
	"testing"
	"time"
)

func TestValidate(t *testing.T) {
	good := Diagnosis{Format: 1, Incident: "x", Verdict: "incident", Confidence: 0.5,
		Causes: []Cause{{Service: "cart", Category: "errors", Action: "restart", From: time.Now(), Confidence: 0.5}},
		Alerts: []AlertRole{{ID: "a1", Role: "cause"}}}
	if p := good.Validate(); len(p) > 0 {
		t.Fatalf("a good diagnosis: %v", p)
	}
	bad := good
	bad.Causes = []Cause{{Service: "", Category: "made_up", Action: "pray", Confidence: 2}}
	bad.Verdict = "maybe"
	if p := bad.Validate(); len(p) < 5 {
		t.Fatalf("a bad diagnosis gave only %d problems: %v", len(p), p)
	}
}

func TestWriteRead(t *testing.T) {
	dir := t.TempDir()
	d := Diagnosis{Format: 1, Incident: "x", Verdict: "no_incident", Confidence: 0.7}
	if err := Write(dir, d); err != nil {
		t.Fatal(err)
	}
	back, err := Read(dir, "x")
	if err != nil {
		t.Fatal(err)
	}
	if back.Verdict != "no_incident" || back.Causes == nil {
		t.Fatalf("read back: %+v", back)
	}
	if err := Write(dir, Diagnosis{Format: 1, Incident: "y", Verdict: "?"}); err == nil {
		t.Fatal("an invalid diagnosis was written")
	}
}
