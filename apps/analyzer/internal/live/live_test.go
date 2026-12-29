package live

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/collect"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/pipeline"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/snapshot"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/webhook"
)

var fired = time.Date(2026, 12, 28, 10, 30, 0, 0, time.UTC)

// source is a fake collector: a deploy of cart 2 minutes before the alert. It remembers the windows asked for.
type source struct {
	mu      sync.Mutex
	windows []collect.Window
}

func (s *source) Collect(_ context.Context, w collect.Window) (*model.Incident, []string) {
	s.mu.Lock()
	s.windows = append(s.windows, w)
	s.mu.Unlock()
	from, to := "1.4.2", "1.5.0"
	return &model.Incident{ID: w.ID, From: w.From, To: w.To, Services: []string{"cart", "frontend"},
		Changes: []model.Change{
			{Time: w.From, Kind: "running", Service: "cart", Version: "1.4.2"},
			{Time: fired.Add(-2 * time.Minute), Kind: "deploy", Service: "cart", Setting: "version", From: &from, To: &to},
		},
	}, []string{"tempo: not configured"}
}

// counting is a fake model that answers cart, bad release, and counts its calls.
type counting struct{ calls int }

func (m *counting) Ask(context.Context, string, string) (string, llm.Usage, error) {
	m.calls++
	return `{"verdict":"incident","confidence":0.8,"causes":[{"service":"cart","category":"bad_release","action":"rollback","confidence":0.8,"evidence":["ev-1"]}]}`,
		llm.Usage{InputTokens: 1000, OutputTokens: 100}, nil
}

func newLive(t *testing.T, cfg Config) (*Live, *source, chan Result) {
	t.Helper()
	src := &source{}
	l := New(cfg, src, slog.New(slog.NewTextHandler(io.Discard, nil)))
	l.now = func() time.Time { return fired.Add(3 * time.Minute) }
	results := make(chan Result, 10)
	l.done = func(r Result) { results <- r }
	return l, src, results
}

func notification(key string, alerts ...model.Alert) webhook.Received {
	return webhook.Received{GroupKey: key, Status: "firing", Alerts: alerts}
}

func alert(id, service string, resolved bool) model.Alert {
	a := model.Alert{ID: id, Name: "AIOpsServiceErrors", Service: service, FiredAt: fired,
		Labels: map[string]string{"k8s_namespace_name": "shop", "service": service}}
	if resolved {
		end := fired.Add(time.Minute)
		a.ResolvedAt = &end
	}
	return a
}

func wait(t *testing.T, results chan Result) Result {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no analysis")
	}
	return Result{}
}

func TestAGroupIsAnalyzedOnceWithItsNewestAlerts(t *testing.T) {
	l, src, results := newLive(t, Config{Settle: 50 * time.Millisecond, Lookback: 30 * time.Minute, Timeout: time.Second, Keep: 5})
	l.Notify(notification("g1", alert("a1", "frontend", false)))
	l.Notify(notification("g1", alert("a1", "frontend", false), alert("a2", "cart", false)))
	r := wait(t, results)
	select {
	case <-results:
		t.Fatal("the group was analyzed twice")
	case <-time.After(150 * time.Millisecond):
	}
	if r.Method != "rules" || r.Collected["alerts"] != 2 || r.Diagnosis.Verdict != "incident" ||
		r.Diagnosis.Causes[0].Service != "cart" || r.Diagnosis.Causes[0].Category != "bad_release" {
		t.Fatalf("result %+v", r)
	}
	if len(r.Warnings) != 1 {
		t.Fatalf("warnings %v", r.Warnings)
	}
	w := src.windows[0]
	if !w.From.Equal(fired.Add(-30*time.Minute)) || !w.To.Equal(fired.Add(3*time.Minute)) ||
		len(w.Namespaces) != 1 || w.Namespaces[0] != "shop" || len(w.Services) != 2 {
		t.Fatalf("window %+v", w)
	}
}

func TestResolvedOnlyIsNotAnalyzed(t *testing.T) {
	l, _, results := newLive(t, Config{Settle: 10 * time.Millisecond, Timeout: time.Second, Keep: 5})
	l.Notify(webhook.Received{GroupKey: "g", Status: "resolved", Alerts: []model.Alert{alert("a1", "cart", true)}})
	select {
	case r := <-results:
		t.Fatalf("analyzed: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestTheModelsHourlyBudget(t *testing.T) {
	m := &counting{}
	l, _, results := newLive(t, Config{Settle: 10 * time.Millisecond, Lookback: 30 * time.Minute, Timeout: time.Second, Keep: 5,
		Model: m, MaxCallsPerHour: 1, Limits: pipeline.DefaultModelOptions, PriceIn: 0.06, PriceOut: 0.24})
	l.Notify(notification("g1", alert("a1", "cart", false)))
	first := wait(t, results)
	l.Notify(notification("g2", alert("a2", "cart", false)))
	second := wait(t, results)
	if m.calls != 1 {
		t.Fatalf("%d model calls", m.calls)
	}
	if first.Method != "model" || first.Fallback != "" || first.Tokens.InputTokens != 1000 {
		t.Fatalf("first %+v", first)
	}
	if second.Method != "rules" || second.Fallback != "the model's hourly budget is used up" {
		t.Fatalf("second %+v", second)
	}
	// an hour later the budget is back
	l.now = func() time.Time { return fired.Add(64 * time.Minute) }
	l.Notify(notification("g3", alert("a3", "cart", false)))
	if third := wait(t, results); third.Method != "model" || m.calls != 2 {
		t.Fatalf("third %+v, %d calls", third, m.calls)
	}
}

func TestDiagnosesNewestFirst(t *testing.T) {
	l, _, results := newLive(t, Config{Settle: 10 * time.Millisecond, Timeout: time.Second, Keep: 2})
	for _, key := range []string{"g1", "g2", "g3"} {
		l.Notify(notification(key, alert("a-"+key, "cart", false)))
		wait(t, results)
	}
	rec := httptest.NewRecorder()
	l.Diagnoses(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/diagnoses", nil))
	var out []Result
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out[0].GroupKey != "g3" || out[1].GroupKey != "g2" {
		t.Fatalf("got %s", rec.Body.String())
	}
}

func TestRecordingAndDownload(t *testing.T) {
	dir := t.TempDir()
	l, _, results := newLive(t, Config{Settle: 10 * time.Millisecond, Lookback: 30 * time.Minute, Timeout: time.Second,
		Keep: 5, RecordDir: dir, KeepSnapshots: 2})
	var ids []string
	for i, key := range []string{"g1", "g2", "g3"} {
		l.now = func() time.Time { return fired.Add(time.Duration(3+i) * time.Minute) }
		l.Notify(notification(key, alert("a-"+key, "cart", false)))
		r := wait(t, results)
		if !r.Recorded {
			t.Fatalf("not recorded: %+v", r.Warnings)
		}
		ids = append(ids, r.Incident)
	}

	// Only the newest two are kept
	rec := httptest.NewRecorder()
	l.Snapshots(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/snapshots", nil))
	var list []recording
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != ids[2] || list[1].ID != ids[1] {
		t.Fatalf("list %+v, ids %v", list, ids)
	}

	// The download: the snapshot (readable by snapshot.Read) and the answer
	mux := http.NewServeMux()
	mux.HandleFunc("GET /snapshots/{id}", l.Snapshot)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/snapshots/"+ids[2], nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("download: %d %s", rec.Code, rec.Body.String())
	}
	out := t.TempDir()
	names := untar(t, rec.Body.Bytes(), out)
	if !slices.Contains(names, "answers/"+ids[2]+".json") || !slices.Contains(names, "snapshot/"+ids[2]+"/incident.json") {
		t.Fatalf("archive %v", names)
	}
	inc, err := snapshot.Read(filepath.Join(out, "snapshot", ids[2]))
	if err != nil {
		t.Fatal(err)
	}
	if len(inc.Alerts) != 1 || len(inc.Changes) != 2 {
		t.Fatalf("read back %+v", inc)
	}
	if _, err := diagnosis.Read(filepath.Join(out, "answers"), ids[2]); err != nil {
		t.Fatal(err)
	}

	// Ids that are not live incident ids are refused before any file is touched
	for _, bad := range []string{"..%2F..%2Fetc", "live-1", ids[0]} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/snapshots/"+bad, nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("%s: %d", bad, rec.Code)
		}
	}
}

func untar(t *testing.T, b []byte, dir string) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		path := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(tr)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOnlyNewAlertsStartAnAnalysis(t *testing.T) {
	l, src, results := newLive(t, Config{Settle: 10 * time.Millisecond, Lookback: 30 * time.Minute, Timeout: time.Second, Keep: 5})
	old := alert("a1", "cart", false)
	l.Notify(notification("g", old))
	wait(t, results)

	// Alertmanager re-sends the group while it fires: nothing new, no analysis
	l.Notify(notification("g", old))
	select {
	case r := <-results:
		t.Fatalf("analyzed again: %+v", r)
	case <-time.After(100 * time.Millisecond):
	}

	// A new alert joins the still-firing group: only it is analyzed, and the window starts from IT
	fresh := alert("a2", "pricing", false)
	fresh.FiredAt = fired.Add(9 * time.Minute)
	l.now = func() time.Time { return fired.Add(12 * time.Minute) }
	l.Notify(notification("g", old, fresh))
	r := wait(t, results)
	if r.Collected["alerts"] != 1 {
		t.Fatalf("alerts %d", r.Collected["alerts"])
	}
	w := src.windows[len(src.windows)-1]
	if !w.From.Equal(fresh.FiredAt.Add(-30*time.Minute)) || len(w.Services) != 1 || w.Services[0] != "pricing" {
		t.Fatalf("window %+v", w)
	}

	// The same alert resolving and firing again (a new start) is new again
	again := old
	again.FiredAt = fired.Add(20 * time.Minute)
	l.Notify(notification("g", old, fresh, again))
	if r := wait(t, results); r.Collected["alerts"] != 1 {
		t.Fatalf("re-fired alert: %+v", r)
	}
}

// failing answers nothing the checks accept: the rules answer, and the result says so.
type failing struct{}

func (failing) Ask(context.Context, string, string) (string, llm.Usage, error) {
	return "", llm.Usage{}, errors.New("no credentials")
}

func TestAFallbackIsTheRules(t *testing.T) {
	l, _, results := newLive(t, Config{Settle: 10 * time.Millisecond, Timeout: time.Second, Keep: 5,
		Model: failing{}, MaxCallsPerHour: 5, Limits: pipeline.DefaultModelOptions})
	l.Notify(notification("g", alert("a1", "cart", false)))
	r := wait(t, results)
	if r.Method != "rules" || !strings.Contains(r.Fallback, "no credentials") {
		t.Fatalf("result %+v", r)
	}
}
