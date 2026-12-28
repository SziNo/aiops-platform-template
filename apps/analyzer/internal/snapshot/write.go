package snapshot

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// Write writes an incident as a snapshot folder that Read reads back: incident.json, alerts.json, changes.json, and
// the line files gzipped (metrics, logs, traces). The live analysis records with it (analyzer serve -record), so a
// real incident can be replayed and scored offline. dir must not exist yet: a snapshot is written once.
func Write(dir string, inc *model.Incident) error {
	if inc.ID == "" {
		return errors.New("an incident without an id")
	}
	if err := os.Mkdir(dir, 0o750); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(dir, "incident.json"), incidentFile{
		Format: Format, ID: inc.ID, From: inc.From, To: inc.To, Services: nonNil(inc.Services),
	}); err != nil {
		return err
	}

	alerts := make([]alertFile, 0, len(inc.Alerts))
	for _, a := range inc.Alerts {
		service := a.Service
		if service == "" {
			service = "platform" // the format needs a service; an alert that names none is about the platform
		}
		alerts = append(alerts, alertFile{ID: a.ID, Alert: a.Name, Service: service, Labels: a.Labels,
			FiredAt: a.FiredAt, ResolvedAt: a.ResolvedAt, Runbook: a.Runbook})
	}
	if err := writeJSON(filepath.Join(dir, "alerts.json"), alerts); err != nil {
		return err
	}

	changes := make([]changeFile, 0, len(inc.Changes))
	for _, c := range inc.Changes {
		changes = append(changes, changeFile{Time: c.Time, Kind: c.Kind, Service: c.Service, Version: c.Version,
			Commit: c.Commit, Configuration: c.Configuration, Container: c.Container, Setting: c.Setting,
			From: c.From, To: c.To, Reason: c.Reason, Message: c.Message, Object: c.Object})
	}
	if err := writeJSON(filepath.Join(dir, "changes.json"), changes); err != nil {
		return err
	}

	if err := writeLines(dir, "metrics", len(inc.Series), func(i int) any {
		s := inc.Series[i]
		values := make([][2]*float64, 0, len(s.Points))
		for _, p := range s.Points {
			at := float64(p.Time.Unix())
			values = append(values, [2]*float64{&at, p.Value})
		}
		return seriesFile{Name: s.Name, Labels: s.Labels, Values: values}
	}); err != nil {
		return err
	}

	if err := writeLines(dir, "logs", len(inc.Logs), func(i int) any {
		l := inc.Logs[i]
		fields := map[string]any{}
		for k, v := range l.Fields {
			fields[k] = v
		}
		// The known fields under the format's names (they win over a field of the same name in the line)
		fields["timestamp"] = l.Time.UTC().Format(time.RFC3339Nano)
		fields["service"] = l.Service
		fields["level"] = l.Level
		fields["message"] = l.Message
		if l.TraceID != "" {
			fields["trace_id"] = l.TraceID
		}
		if l.Container != "" {
			fields["container"] = l.Container
		}
		return fields
	}); err != nil {
		return err
	}

	return writeLines(dir, "traces", len(inc.Traces), func(i int) any {
		t := inc.Traces[i]
		spans := make([]spanFile, 0, len(t.Spans))
		for _, s := range t.Spans {
			sf := spanFile{SpanID: s.ID, Service: s.Service, Name: s.Name, Kind: s.Kind, Start: s.Start,
				DurationMs: float64(s.Duration) / float64(time.Millisecond), Error: s.Error, Attributes: s.Attributes}
			if s.ParentID != "" {
				parent := s.ParentID
				sf.ParentID = &parent
			}
			spans = append(spans, sf)
		}
		return traceFile{TraceID: t.ID, Why: t.Why, Spans: spans}
	})
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// writeLines writes <dir>/<name>.jsonl.gz, one JSON value per line; nothing when there are no lines (the files are
// optional, and an empty one would only say the same).
func writeLines(dir, name string, n int, line func(int) any) (err error) {
	if n == 0 {
		return nil
	}
	path := filepath.Join(dir, name+".jsonl.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- a folder the analyzer made
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	gz := gzip.NewWriter(f)
	enc := json.NewEncoder(gz)
	for i := range n {
		if err := enc.Encode(line(i)); err != nil {
			return fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
	}
	return gz.Close()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
