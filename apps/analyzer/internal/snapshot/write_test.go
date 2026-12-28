package snapshot

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// A snapshot written and read back is the same incident (the examples hold every kind of data).
func TestWriteThenReadIsTheSame(t *testing.T) {
	for _, name := range []string{"shopfront-bad-release", "shopfront-quiet"} {
		in, err := Read(filepath.Join("..", "..", "..", "..", "examples", "incidents", "dev", name))
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(t.TempDir(), name)
		if err := Write(dir, in); err != nil {
			t.Fatal(err)
		}
		out, err := Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		normalize(in)
		normalize(out)
		if !reflect.DeepEqual(in, out) {
			t.Fatalf("%s: read back differently\nin:  %+v\nout: %+v", name, in, out)
		}
		if err := Write(dir, in); err == nil {
			t.Fatalf("%s: a second write into the same folder was allowed", name)
		}
	}
}

// normalize leaves out what a round trip may change without changing the meaning: the log lines' Fields map holds
// the known fields too (by design), and time zones.
func normalize(inc *model.Incident) {
	for i := range inc.Logs {
		inc.Logs[i].Fields = nil
		inc.Logs[i].Time = inc.Logs[i].Time.UTC()
	}
	for i := range inc.Traces {
		for j := range inc.Traces[i].Spans {
			s := &inc.Traces[i].Spans[j]
			s.Start = s.Start.UTC()
			s.Duration = s.Duration.Round(time.Microsecond)
		}
	}
}

func TestAnAlertWithoutAServiceIsThePlatforms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "x")
	inc := &model.Incident{ID: "x", Alerts: []model.Alert{{ID: "a", Name: "KubeNodeNotReady", FiredAt: time.Now()}}}
	if err := Write(dir, inc); err != nil {
		t.Fatal(err)
	}
	out, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if out.Alerts[0].Service != "platform" {
		t.Fatalf("service %q", out.Alerts[0].Service)
	}
}
