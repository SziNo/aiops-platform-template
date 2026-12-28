package live

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/collect"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/pipeline"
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
