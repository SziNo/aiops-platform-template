// Package snapshot reads an incident snapshot: the analyzer's own format for "what the platform knew around an
// incident" (docs/aiops/formats.md). The live collectors (phase P5) will write the same format, so a real incident
// can be replayed offline; a project can write it too, to test the analyzer with its own incidents.
//
// A snapshot folder holds incident.json and alerts.json (required), changes.json, metrics, logs and traces
// (optional: an app without traces is still analyzed). The line files may be plain (.jsonl) or gzipped (.jsonl.gz).
// truth.json, if the folder has one, is never opened here: it is for the scorer only.
package snapshot

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// Format is the snapshot format version this package reads and writes.
const Format = 1

// maxLine is the longest line accepted in a line file: one metric series of a long incident is one line.
const maxLine = 64 << 20

type incidentFile struct {
	Format   int       `json:"format"`
	ID       string    `json:"id"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Services []string  `json:"services"`
}

type alertFile struct {
	ID         string            `json:"id"`
	Alert      string            `json:"alert"`
	Service    string            `json:"service"`
	Labels     map[string]string `json:"labels"`
	FiredAt    time.Time         `json:"firedAt"`
	ResolvedAt *time.Time        `json:"resolvedAt"`
	Runbook    string            `json:"runbook"`
}

type changeFile struct {
	Time          time.Time `json:"time"`
	Kind          string    `json:"kind"`
	Service       string    `json:"service"`
	Version       string    `json:"version"`
	Commit        string    `json:"commit"`
	Configuration string    `json:"configuration"`
	Container     string    `json:"container"`
	Setting       string    `json:"setting"`
	From          *string   `json:"from"`
	To            *string   `json:"to"`
	Reason        string    `json:"reason"`
	Message       string    `json:"message"`
	Object        string    `json:"object"`
}

type seriesFile struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels"`
	Values [][2]*float64     `json:"values"` // [unix seconds, number or null]
}

type spanFile struct {
	SpanID     string         `json:"spanId"`
	ParentID   *string        `json:"parentId"`
	Service    string         `json:"service"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Start      time.Time      `json:"start"`
	DurationMs float64        `json:"durationMs"`
	Error      bool           `json:"error"`
	Attributes map[string]any `json:"attributes"`
}

type traceFile struct {
	TraceID string     `json:"traceId"`
	Why     string     `json:"why"`
	Spans   []spanFile `json:"spans"`
}

var changeKinds = []string{"running", "start", "deploy", "rollback", "event"}

// Read reads one snapshot folder.
func Read(dir string) (*model.Incident, error) {
	var inc incidentFile
	if err := readJSON(filepath.Join(dir, "incident.json"), &inc, true); err != nil {
		return nil, err
	}
	if inc.Format != Format {
		return nil, fmt.Errorf("%s: format %d, this analyzer reads format %d", dir, inc.Format, Format)
	}
	if inc.ID == "" {
		return nil, fmt.Errorf("%s: incident.json has no id", dir)
	}
	out := &model.Incident{ID: inc.ID, From: inc.From, To: inc.To, Services: inc.Services}

	var alerts []alertFile
	if err := readJSON(filepath.Join(dir, "alerts.json"), &alerts, true); err != nil {
		return nil, err
	}
	for _, a := range alerts {
		if a.ID == "" || a.Service == "" {
			return nil, fmt.Errorf("%s: an alert without an id or a service", dir)
		}
		out.Alerts = append(out.Alerts, model.Alert{
			ID: a.ID, Name: a.Alert, Service: a.Service, Labels: a.Labels,
			FiredAt: a.FiredAt, ResolvedAt: a.ResolvedAt, Runbook: a.Runbook,
		})
	}

	var changes []changeFile
	if err := readJSON(filepath.Join(dir, "changes.json"), &changes, false); err != nil {
		return nil, err
	}
	for _, c := range changes {
		if !slices.Contains(changeKinds, c.Kind) {
			return nil, fmt.Errorf("%s: a change of unknown kind %q (%v)", dir, c.Kind, changeKinds)
		}
		out.Changes = append(out.Changes, model.Change{
			Time: c.Time, Kind: c.Kind, Service: c.Service, Version: c.Version, Commit: c.Commit,
			Configuration: c.Configuration, Container: c.Container, Setting: c.Setting, From: c.From, To: c.To,
			Reason: c.Reason, Message: c.Message, Object: c.Object,
		})
	}

	if err := readLines(dir, "metrics", func(line []byte) error {
		var s seriesFile
		if err := json.Unmarshal(line, &s); err != nil {
			return err
		}
		series := model.Series{Name: s.Name, Labels: s.Labels, Points: make([]model.Point, 0, len(s.Values))}
		for _, v := range s.Values {
			if v[0] == nil {
				return errors.New("a sample without a time")
			}
			series.Points = append(series.Points, model.Point{Time: time.Unix(int64(*v[0]), 0).UTC(), Value: v[1]})
		}
		out.Series = append(out.Series, series)
		return nil
	}); err != nil {
		return nil, err
	}

	if err := readLines(dir, "logs", func(line []byte) error {
		fields := map[string]any{}
		if err := json.Unmarshal(line, &fields); err != nil {
			return err
		}
		l := model.LogLine{
			Level: text(fields, "level"), Service: text(fields, "service"), Message: text(fields, "message"),
			TraceID: text(fields, "trace_id"), Container: text(fields, "container"), Fields: fields,
		}
		ts := text(fields, "timestamp")
		if ts == "" || l.Service == "" {
			return errors.New("a log line needs a timestamp and a service")
		}
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return fmt.Errorf("a log line's timestamp: %w", err)
		}
		l.Time = t
		out.Logs = append(out.Logs, l)
		return nil
	}); err != nil {
		return nil, err
	}

	if err := readLines(dir, "traces", func(line []byte) error {
		var t traceFile
		if err := json.Unmarshal(line, &t); err != nil {
			return err
		}
		trace := model.Trace{ID: t.TraceID, Why: t.Why, Spans: make([]model.Span, 0, len(t.Spans))}
		for _, s := range t.Spans {
			span := model.Span{
				ID: s.SpanID, Service: s.Service, Name: s.Name, Kind: s.Kind, Start: s.Start,
				Duration: time.Duration(s.DurationMs * float64(time.Millisecond)), Error: s.Error, Attributes: s.Attributes,
			}
			if s.ParentID != nil {
				span.ParentID = *s.ParentID
			}
			trace.Spans = append(trace.Spans, span)
		}
		out.Traces = append(out.Traces, trace)
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// Folders lists the snapshot folders of a collection: <root>/<set>/<incident>/incident.json. set "" means every
// set. The order is the folders' paths, so a run is repeatable.
func Folders(root, set string) ([]string, error) {
	pattern := filepath.Join(root, "*", "*", "incident.json")
	if set != "" {
		pattern = filepath.Join(root, set, "*", "incident.json")
	}
	files, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(files))
	for _, f := range files {
		dirs = append(dirs, filepath.Dir(f))
	}
	slices.Sort(dirs)
	if len(dirs) == 0 {
		return nil, fmt.Errorf("no snapshots under %s (expected <root>/<set>/<incident>/incident.json)", root)
	}
	return dirs, nil
}

func readJSON(path string, v any, required bool) error {
	b, err := os.ReadFile(path) // #nosec G304 -- a snapshot folder the user named
	if errors.Is(err, fs.ErrNotExist) && !required {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// readLines calls each for every non-empty line of <dir>/<name>.jsonl or <dir>/<name>.jsonl.gz; neither: nothing.
func readLines(dir, name string, each func([]byte) error) error {
	path := filepath.Join(dir, name+".jsonl")
	f, err := os.Open(path) // #nosec G304 -- a snapshot folder the user named
	gzipped := false
	if errors.Is(err, fs.ErrNotExist) {
		path += ".gz"
		f, err = os.Open(path) // #nosec G304 -- a snapshot folder the user named
		gzipped = true
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }() // read only: a close error changes nothing

	var r io.Reader = f
	if gzipped {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1<<20), maxLine)
	for n := 1; scanner.Scan(); n++ {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		if err := each(scanner.Bytes()); err != nil {
			return fmt.Errorf("%s line %d: %w", path, n, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func text(fields map[string]any, key string) string {
	s, _ := fields[key].(string)
	return s
}
