// Package live runs the analysis in the cluster: an Alertmanager notification waits a little for the rest of its
// group, then the window around it is collected (internal/collect) and analyzed by the very pipeline that replay
// and score measure: the rules, then the model if it is on and its hourly budget allows. Each diagnosis is logged as
// one JSON line (Loki keeps it) and kept for GET /diagnoses.
package live

import (
	"context"
	"crypto/sha1" // #nosec G505 -- an id for a group key, not a security use
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/collect"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/pipeline"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/webhook"
)

// Source collects a window (internal/collect.Collector; a fake in the tests).
type Source interface {
	Collect(ctx context.Context, w collect.Window) (*model.Incident, []string)
}

// Config is how the live analysis runs.
type Config struct {
	Settle          time.Duration // wait this long after a group's first notification: its other alerts arrive meanwhile
	Lookback        time.Duration // collect from this long before the first alert fired
	Timeout         time.Duration // one analysis (collection + model) at most this long
	Keep            int           // diagnoses kept for GET /diagnoses
	Model           llm.Model     // nil: the rules alone
	MaxCallsPerHour int           // the model's budget; beyond it the rules answer
	Limits          pipeline.ModelOptions
	PriceIn         float64 // USD per million tokens, for the log line's cost
	PriceOut        float64
	RecordDir       string // "" = no recording; else each analysis' snapshot and diagnosis are saved here
	KeepSnapshots   int    // the newest this many recordings are kept, older ones deleted
}

// Result is one live diagnosis with what it was made from.
type Result struct {
	At         time.Time           `json:"at"`
	GroupKey   string              `json:"groupKey"`
	Incident   string              `json:"incident"`
	From       time.Time           `json:"from"`
	To         time.Time           `json:"to"`
	Method     string              `json:"method"`             // who gave the diagnosis: rules or model (rules after a fallback)
	Fallback   string              `json:"fallback,omitempty"` // why the model's answer was not used
	Warnings   []string            `json:"warnings,omitempty"` // sources that failed
	Collected  map[string]int      `json:"collected"`          // how much of each kind was found
	Tokens     llm.Usage           `json:"tokens"`
	Diagnosis  diagnosis.Diagnosis `json:"diagnosis"`
	Incomplete bool                `json:"incomplete,omitempty"` // the timeout cut the analysis short
	Recorded   bool                `json:"recorded,omitempty"`   // the snapshot is saved (GET /snapshots/<incident>)
}

type pending struct {
	alerts []model.Alert
	timer  *time.Timer
}

// Live is the live analysis.
type Live struct {
	cfg Config
	src Source
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	pending map[string]*pending
	seen    map[string]time.Time // the alerts already analyzed (fingerprint + start), and when: see Notify
	results []Result             // the newest last
	calls   []time.Time          // the model calls of the last hour

	running sync.Mutex   // one analysis at a time: the sources and the model are not hammered
	done    func(Result) // called after each analysis (the tests wait on it)
}

// New returns a live analysis reading from src.
func New(cfg Config, src Source, log *slog.Logger) *Live {
	if cfg.Keep < 1 {
		cfg.Keep = 1
	}
	return &Live{cfg: cfg, src: src, log: log, now: time.Now, pending: map[string]*pending{}, seen: map[string]time.Time{}}
}

// seenFor is how long an analyzed alert is remembered: longer than any incident, shorter than a day of alerts.
const seenFor = 6 * time.Hour

// Notify takes a notification (webhook.Handler's hook). Only the group's NEW firing alerts count: those not analyzed
// before (an alert is its fingerprint and its start: one that resolves and fires again is new). They start, or join,
// a wait of cfg.Settle. A group whose alerts were all analyzed already (Alertmanager re-sends a group while it
// fires) starts nothing. It never blocks.
//
// Why only the new ones (the live test, P7): an incident that begins while an earlier one's alerts still fire comes
// in the same group. With the old alerts in it, the window was anchored on the OLD first alert, and the new cause
// (a deploy minutes later) looked like it came after the incident had started.
func (l *Live) Notify(r webhook.Received) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for key, at := range l.seen {
		if now.Sub(at) > seenFor {
			delete(l.seen, key)
		}
	}
	var fresh []model.Alert
	for _, a := range r.Alerts {
		if a.ResolvedAt == nil {
			if _, done := l.seen[seenKey(a)]; !done {
				fresh = append(fresh, a)
			}
		}
	}
	if len(fresh) == 0 {
		return
	}
	if p, ok := l.pending[r.GroupKey]; ok {
		p.alerts = fresh // Alertmanager sends the whole group every time: the newest list is the full one
		return
	}
	p := &pending{alerts: fresh}
	p.timer = time.AfterFunc(l.cfg.Settle, func() { l.analyze(r.GroupKey) })
	l.pending[r.GroupKey] = p
}

func (l *Live) analyze(groupKey string) {
	l.mu.Lock()
	p := l.pending[groupKey]
	delete(l.pending, groupKey)
	if p != nil {
		for _, a := range p.alerts {
			l.seen[seenKey(a)] = l.now()
		}
	}
	l.mu.Unlock()
	if p == nil {
		return
	}

	l.running.Lock()
	defer l.running.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), l.cfg.Timeout)
	defer cancel()

	now := l.now().UTC()
	w := window(groupKey, p.alerts, now, l.cfg.Lookback)
	inc, warnings := l.src.Collect(ctx, w)
	inc.Alerts = p.alerts

	res := Result{At: now, GroupKey: groupKey, Incident: w.ID, From: w.From, To: w.To, Method: "rules", Warnings: warnings,
		Collected: map[string]int{"alerts": len(inc.Alerts), "changes": len(inc.Changes), "series": len(inc.Series),
			"logs": len(inc.Logs), "traces": len(inc.Traces), "services": len(inc.Services)}}
	if l.cfg.Model != nil && l.takeCall(now) {
		mr := pipeline.WithModel(ctx, inc, l.cfg.Model, l.cfg.Limits)
		res.Method, res.Fallback, res.Tokens, res.Diagnosis = "model", mr.Fallback, mr.Usage, mr.Diagnosis
		if mr.Fallback != "" {
			res.Method = "rules" // the model was asked, but its answer was not used (the reason is in Fallback)
		}
	} else {
		res.Diagnosis = pipeline.Rules(inc).Diagnosis
		if l.cfg.Model != nil {
			res.Fallback = "the model's hourly budget is used up"
		}
	}
	res.Incomplete = ctx.Err() != nil
	if l.cfg.RecordDir != "" {
		if err := l.record(inc, res); err != nil {
			res.Warnings = append(res.Warnings, "record: "+err.Error())
		} else {
			res.Recorded = true
		}
	}

	l.mu.Lock()
	l.results = append(l.results, res)
	if len(l.results) > l.cfg.Keep {
		l.results = l.results[len(l.results)-l.cfg.Keep:]
	}
	l.mu.Unlock()
	l.logResult(res)
	if l.done != nil {
		l.done(res)
	}
}

// takeCall spends one call of the hourly budget, if there is one left.
func (l *Live) takeCall(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = slices.DeleteFunc(l.calls, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
	if len(l.calls) >= l.cfg.MaxCallsPerHour {
		return false
	}
	l.calls = append(l.calls, now)
	return true
}

func seenKey(a model.Alert) string { return a.ID + "@" + a.FiredAt.UTC().Format(time.RFC3339) }

// window: from Lookback before the first alert to now, in the namespaces and services the alerts name.
func window(groupKey string, alerts []model.Alert, now time.Time, lookback time.Duration) collect.Window {
	first := now
	var namespaces, services []string
	for _, a := range alerts {
		if a.FiredAt.Before(first) {
			first = a.FiredAt
		}
		for _, key := range []string{"namespace", "k8s_namespace_name", "exported_namespace"} {
			if ns := a.Labels[key]; ns != "" && !slices.Contains(namespaces, ns) {
				namespaces = append(namespaces, ns)
			}
		}
		if a.Service != "" && !slices.Contains(services, a.Service) {
			services = append(services, a.Service)
		}
	}
	slices.Sort(namespaces)
	slices.Sort(services)
	sum := sha1.Sum([]byte(groupKey)) // #nosec G401 -- an id, not a security use
	return collect.Window{
		ID:   "live-" + now.Format("20060102T150405Z") + "-" + hex.EncodeToString(sum[:4]),
		From: first.Add(-lookback), To: now, Namespaces: namespaces, Services: services,
	}
}

func (l *Live) logResult(r Result) {
	attrs := []any{"incident", r.Incident, "method", r.Method, "verdict", r.Diagnosis.Verdict,
		"confidence", r.Diagnosis.Confidence, "collected", r.Collected}
	if len(r.Diagnosis.Causes) > 0 {
		c := r.Diagnosis.Causes[0]
		attrs = append(attrs, "service", c.Service, "category", c.Category, "action", c.Action, "explanation", c.Explanation)
	}
	if r.Fallback != "" {
		attrs = append(attrs, "fallback", r.Fallback)
	}
	if len(r.Warnings) > 0 {
		attrs = append(attrs, "warnings", r.Warnings)
	}
	if r.Tokens.InputTokens > 0 {
		cost := (float64(r.Tokens.InputTokens)*l.cfg.PriceIn + float64(r.Tokens.OutputTokens)*l.cfg.PriceOut) / 1e6
		attrs = append(attrs, "tokens_in", r.Tokens.InputTokens, "tokens_out", r.Tokens.OutputTokens, "usd", cost)
	}
	if r.Incomplete {
		attrs = append(attrs, "incomplete", true)
	}
	l.log.Info("diagnosis", attrs...)
}

// Diagnoses serves GET /diagnoses: the diagnoses kept, newest first.
func (l *Live) Diagnoses(w http.ResponseWriter, _ *http.Request) {
	l.mu.Lock()
	out := make([]Result, len(l.results))
	for i, r := range l.results {
		out[len(l.results)-1-i] = r
	}
	l.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
