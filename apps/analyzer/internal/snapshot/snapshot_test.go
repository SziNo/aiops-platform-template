package snapshot

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The repository's own examples (examples/incidents): a made-up shop, nothing of any real application.
const examples = "../../../../examples/incidents"

func TestReadExample(t *testing.T) {
	inc, err := Read(filepath.Join(examples, "dev", "shopfront-bad-release"))
	if err != nil {
		t.Fatal(err)
	}
	if inc.ID != "shopfront-bad-release" || len(inc.Services) != 3 {
		t.Fatalf("incident: %q with %d services", inc.ID, len(inc.Services))
	}
	if len(inc.Alerts) != 2 || inc.Alerts[0].Service != "cart" || inc.Alerts[0].ResolvedAt == nil {
		t.Fatalf("alerts: %+v", inc.Alerts)
	}
	kinds := map[string]int{}
	for _, c := range inc.Changes {
		kinds[c.Kind]++
	}
	if kinds["deploy"] != 1 || kinds["rollback"] != 1 || kinds["event"] != 1 || kinds["start"] != 2 {
		t.Fatalf("changes by kind: %v", kinds)
	}
	if len(inc.Series) != 4 || len(inc.Series[0].Points) != 13 {
		t.Fatalf("series: %d, points of the first: %d", len(inc.Series), len(inc.Series[0].Points))
	}
	if len(inc.Logs) != 8 || inc.Logs[2].Level != "error" || inc.Logs[2].Fields["status"] != 500.0 {
		t.Fatalf("logs: %d, the third: %+v", len(inc.Logs), inc.Logs[2])
	}
	if len(inc.Traces) != 3 || len(inc.Traces[1].Spans) != 3 || inc.Traces[1].Spans[2].ParentID == "" {
		t.Fatalf("traces: %+v", inc.Traces)
	}
}

func TestOptionalFilesMayBeMissing(t *testing.T) {
	inc, err := Read(filepath.Join(examples, "dev", "shopfront-quiet")) // no metrics, no traces
	if err != nil {
		t.Fatal(err)
	}
	if len(inc.Alerts) != 0 || len(inc.Series) != 0 || len(inc.Traces) != 0 || len(inc.Logs) != 1 {
		t.Fatalf("quiet: %d alerts, %d series, %d traces, %d logs", len(inc.Alerts), len(inc.Series), len(inc.Traces), len(inc.Logs))
	}
}

func TestGzippedLines(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "incident.json"), `{"format":1,"id":"x","from":"2026-01-01T00:00:00Z","to":"2026-01-01T00:10:00Z","services":["a"]}`)
	write(t, filepath.Join(dir, "alerts.json"), `[]`)
	f, err := os.Create(filepath.Join(dir, "logs.jsonl.gz")) // #nosec G304 -- a test's own temporary folder
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(`{"timestamp":"2026-01-01T00:01:00Z","service":"a","message":"hello"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	inc, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(inc.Logs) != 1 || inc.Logs[0].Message != "hello" {
		t.Fatalf("logs: %+v", inc.Logs)
	}
}

func TestRefusals(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"another format":     {"incident.json": `{"format":2,"id":"x"}`, "alerts.json": `[]`},
		"no alerts.json":     {"incident.json": `{"format":1,"id":"x"}`},
		"unknown change":     {"incident.json": `{"format":1,"id":"x"}`, "alerts.json": `[]`, "changes.json": `[{"kind":"surprise"}]`},
		"log without source": {"incident.json": `{"format":1,"id":"x"}`, "alerts.json": `[]`, "logs.jsonl": `{"message":"who?"}`},
	} {
		dir := t.TempDir()
		for file, content := range files {
			write(t, filepath.Join(dir, file), content)
		}
		if _, err := Read(dir); err == nil {
			t.Errorf("%s: read without an error", name)
		}
	}
}

func TestFolders(t *testing.T) {
	dirs, err := Folders(examples, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 2 || !strings.HasSuffix(dirs[0], "shopfront-bad-release") {
		t.Fatalf("folders: %v", dirs)
	}
	if _, err := Folders(examples, "holdout"); err == nil {
		t.Fatal("an empty set gave no error")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
