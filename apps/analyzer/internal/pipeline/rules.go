package pipeline

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// lookback is how far before the first alert a change or an error still counts as a possible cause.
const lookback = 15 * time.Minute

// Evidence is one fact a diagnosis rests on. The ids are cited in diagnosis.Cause.Evidence.
type Evidence struct {
	ID      string
	Kind    string // alert, change, event, log, trace
	Service string
	Time    time.Time
	Text    string
}

// Result is the diagnosis, the evidence behind it, and the ranked candidates (the model step gets the top ones).
type Result struct {
	Diagnosis  diagnosis.Diagnosis
	Evidence   []Evidence
	Candidates []Candidate
}

// Candidate is a service that may hold the cause, as the rules see it: its points, their guess of the kind and the
// first step, the time window, and the evidence that speaks for it.
type Candidate struct {
	Service  string
	Score    float64
	Category string
	Action   string
	From     time.Time
	To       *time.Time
	Deploy   *time.Time // its deploy just before the first alert, if any
	Alert    string     // the id of its earliest alert, if any
	Evidence []string
}

// candidate is one service that may hold the cause, with what speaks for it.
type candidate struct {
	service   string
	score     float64
	alerts    []model.Alert // its own alerts, in time order
	deploy    *model.Change // the last deploy of it before the first alert
	rollback  *model.Change // a rollback of it after that deploy
	errorLogs int
	errorOrig int // failed traces in which its span is the deepest one with an error
	selfSlow  time.Duration
	event     string // the strongest Kubernetes event about it: oom, crash, unhealthy
	newcomer  bool   // started during the window without having run before: a job, another workload
	firstSign time.Time
	evidence  []string
	calledBy  map[string]bool
	callsInto map[string]bool
}

// Rules is steps 1-3 of the design: one case per snapshot, the topology and the changes, a ranking by rules.
func Rules(inc *model.Incident) Result {
	var r Result
	d := diagnosis.Diagnosis{Format: diagnosis.Format, Incident: inc.ID, Verdict: "no_incident", Confidence: 0.7}
	addEvidence := func(kind, service string, at time.Time, text string) string {
		id := fmt.Sprintf("ev-%d", len(r.Evidence)+1)
		r.Evidence = append(r.Evidence, Evidence{ID: id, Kind: kind, Service: service, Time: at, Text: text})
		return id
	}

	// Step 1: the case. A snapshot is one window; its alerts, deduplicated by name and service, are one case.
	alerts := slices.Clone(inc.Alerts)
	sort.SliceStable(alerts, func(i, j int) bool { return alerts[i].FiredAt.Before(alerts[j].FiredAt) })
	for _, a := range alerts {
		d.Alerts = append(d.Alerts, diagnosis.AlertRole{ID: a.ID, Role: "symptom"})
	}
	if len(alerts) == 0 {
		r.Diagnosis = d
		return r
	}
	d.Verdict, d.Confidence = "incident", 0.8
	start := alerts[0].FiredAt
	from := start.Add(-lookback)

	cands := map[string]*candidate{}
	get := func(service string) *candidate {
		if service == "" {
			service = "platform"
		}
		c, ok := cands[service]
		if !ok {
			c = &candidate{service: service, calledBy: map[string]bool{}, callsInto: map[string]bool{}}
			cands[service] = c
		}
		return c
	}
	sign := func(c *candidate, at time.Time) {
		if c.firstSign.IsZero() || at.Before(c.firstSign) {
			c.firstSign = at
		}
	}

	// Step 2a: the topology, from the traces: who calls whom.
	for _, t := range inc.Traces {
		byID := map[string]model.Span{}
		for _, s := range t.Spans {
			byID[s.ID] = s
		}
		for _, s := range t.Spans {
			if p, ok := byID[s.ParentID]; ok && p.Service != s.Service && p.Service != "" && s.Service != "" {
				get(p.Service).callsInto[s.Service] = true
				get(s.Service).calledBy[p.Service] = true
			}
		}
	}

	// Step 2b: what changed. Deploys before the first alert, rollbacks after them, starts, Kubernetes events.
	running := map[string]bool{}
	for i := range inc.Changes {
		ch := &inc.Changes[i]
		switch ch.Kind {
		case "running":
			running[ch.Service] = true
		case "deploy":
			if !ch.Time.Before(from) && !ch.Time.After(start) {
				c := get(ch.Service)
				c.deploy, c.rollback = ch, nil
				c.evidence = append(c.evidence, addEvidence("change", ch.Service, ch.Time,
					fmt.Sprintf("deploy of %s: %s %s -> %s", ch.Service, ch.Setting, deref(ch.From), deref(ch.To))))
				sign(c, ch.Time)
			}
		case "rollback":
			if c := cands[ch.Service]; c != nil && c.deploy != nil && ch.Time.After(c.deploy.Time) {
				c.rollback = ch
			}
		case "start":
			if !running[ch.Service] && !ch.Time.Before(from) && !ch.Time.After(start) {
				c := get(ch.Service)
				c.newcomer = true
				c.evidence = append(c.evidence, addEvidence("change", ch.Service, ch.Time,
					fmt.Sprintf("%s started during the window, and was not running before", ch.Service)))
				sign(c, ch.Time)
			}
			running[ch.Service] = true
		case "event":
			if ch.Time.Before(from) {
				continue
			}
			kind := eventKind(ch.Reason)
			if kind == "" {
				continue
			}
			c := get(serviceOfEvent(ch, inc.Services))
			if strength(kind) > strength(c.event) {
				c.event = kind
			}
			c.evidence = append(c.evidence, addEvidence("event", c.service, ch.Time,
				fmt.Sprintf("Kubernetes %s on %s: %s", ch.Reason, ch.Object, ch.Message)))
			sign(c, ch.Time)
		}
	}

	// Step 2c: the signals of each service: its alerts, its error logs, where errors start in traces, slow spans.
	for _, a := range alerts {
		c := get(a.Service)
		c.alerts = append(c.alerts, a)
		c.evidence = append(c.evidence, addEvidence("alert", a.Service, a.FiredAt, fmt.Sprintf("alert %s fired on %s", a.Name, a.Service)))
		sign(c, a.FiredAt)
	}
	logEvidence := map[string]int{}
	for _, l := range inc.Logs {
		if l.Time.Before(from) || l.Time.After(start.Add(5*time.Minute)) || !isError(l.Level) {
			continue
		}
		c := get(l.Service)
		c.errorLogs++
		sign(c, l.Time)
		if logEvidence[l.Service] < 2 { // two lines per service are enough to show the kind of error
			logEvidence[l.Service]++
			c.evidence = append(c.evidence, addEvidence("log", l.Service, l.Time, truncate(l.Message, 200)))
		}
	}
	traceEvidence := map[string]bool{}
	for _, t := range inc.Traces {
		if t.Why == "failed" {
			if s, ok := deepestError(t); ok {
				c := get(s.Service)
				c.errorOrig++
				sign(c, s.Start)
				if !traceEvidence[s.Service] {
					traceEvidence[s.Service] = true
					c.evidence = append(c.evidence, addEvidence("trace", s.Service, s.Start,
						fmt.Sprintf("errors start in %s (%s), trace %s", s.Service, s.Name, t.ID)))
				}
			}
		}
		if t.Why == "slow" {
			for service, self := range selfTimes(t) {
				get(service).selfSlow += self
			}
		}
	}

	// Step 3: the ranking. Each signal adds to its service; the service with the most is the cause.
	totalErrors, totalOrig := 0, 0
	var slowest *candidate
	for _, c := range cands {
		totalErrors += c.errorLogs
		totalOrig += c.errorOrig
		if c.selfSlow > 0 && (slowest == nil || c.selfSlow > slowest.selfSlow) {
			slowest = c
		}
	}
	for _, c := range cands {
		names := map[string]bool{}
		for _, a := range c.alerts {
			names[a.Name] = true
		}
		c.score += math.Min(float64(len(names)), 2)
		if len(c.alerts) > 0 && c.alerts[0].ID == alerts[0].ID {
			c.score++
		}
		if c.deploy != nil {
			c.score += 3
		}
		if c.newcomer && len(c.alerts) == 0 {
			c.score += 2.5
		}
		switch c.event {
		case "oom", "crash":
			c.score += 3
		case "unhealthy":
			c.score += 0.5
		}
		if totalOrig > 0 {
			c.score += 2 * float64(c.errorOrig) / float64(totalOrig)
		}
		if totalErrors > 0 {
			c.score += 1.5 * float64(c.errorLogs) / float64(totalErrors)
		}
		if c == slowest {
			c.score += 2
		}
		// Downstream of the others: a service called by the ones that alert, with signs of its own.
		if hasOwnSigns(c) {
			for caller := range c.calledBy {
				if cc := cands[caller]; cc != nil && len(cc.alerts) > 0 {
					c.score++
					break
				}
			}
		}
	}

	ranked := make([]*candidate, 0, len(cands))
	for _, c := range cands {
		ranked = append(ranked, c)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].service < ranked[j].service
	})
	for _, c := range ranked {
		category, action := classify(c, slowest)
		cand := Candidate{Service: c.service, Score: c.score, Category: category, Action: action, From: c.firstSign, Evidence: c.evidence}
		if c.deploy != nil {
			t := c.deploy.Time
			cand.From, cand.Deploy = t, &t
		}
		if c.rollback != nil {
			t := c.rollback.Time
			cand.To = &t
		} else if last := lastResolved(c.alerts); last != nil {
			cand.To = last
		}
		if len(c.alerts) > 0 {
			cand.Alert = c.alerts[0].ID
		}
		r.Candidates = append(r.Candidates, cand)
	}
	top := r.Candidates[0]
	cause := diagnosis.Cause{
		Service: top.Service, Category: top.Category, Action: top.Action, From: top.From, To: top.To,
		Confidence: math.Max(0.3, math.Min(0.9, 0.3+0.08*top.Score)), Evidence: top.Evidence,
		Explanation: explain(ranked[0], top.Category),
	}
	r.Diagnosis = Complete(d, inc, cause, top)
	return r
}

// Complete fills in what follows from the chosen cause: its earliest alert is the "cause" alert (none when it has no
// alert), and its deploy just before the first alert is the guilty one when the cause is a release or a setting.
func Complete(d diagnosis.Diagnosis, inc *model.Incident, cause diagnosis.Cause, c Candidate) diagnosis.Diagnosis {
	d.Causes = []diagnosis.Cause{cause}
	for i := range d.Alerts {
		d.Alerts[i].Role = "symptom"
		if c.Alert != "" && d.Alerts[i].ID == c.Alert {
			d.Alerts[i].Role = "cause"
		}
	}
	d.Changes = nil
	for _, ch := range inc.Changes {
		if ch.IsDeploy() {
			guilty := ch.Kind == "deploy" && c.Deploy != nil && ch.Time.Equal(*c.Deploy) &&
				(cause.Category == "bad_release" || cause.Category == "bad_configuration")
			d.Changes = append(d.Changes, diagnosis.ChangeGuilt{Time: ch.Time, IsCause: guilty})
		}
	}
	return d
}

func classify(c, slowest *candidate) (string, string) {
	switch {
	case c.deploy != nil && c.deploy.Setting == "version":
		return "bad_release", "rollback"
	case c.deploy != nil:
		return "bad_configuration", "rollback"
	case c.event == "oom":
		return "memory_leak", "restart"
	case c.event == "crash":
		return "unavailable", "restart"
	case c.newcomer && len(c.alerts) == 0:
		return "resource_contention", "stop_job"
	case c.errorOrig > 0 || c.errorLogs > 0:
		return "errors", "restart"
	case c == slowest:
		if len(c.alerts) == 0 && len(c.callsInto) == 0 {
			return "slow_responses", "contact_provider" // only called, never calling: a dependency
		}
		return "slow_responses", "scale_out"
	}
	return "unknown", "restart"
}

func explain(c *candidate, category string) string {
	var parts []string
	if c.deploy != nil {
		parts = append(parts, "it was deployed just before the first alert")
	}
	if c.errorOrig > 0 {
		parts = append(parts, fmt.Sprintf("failed requests start in it (%d traces)", c.errorOrig))
	}
	if c.errorLogs > 0 {
		parts = append(parts, fmt.Sprintf("it logged %d errors", c.errorLogs))
	}
	if c.newcomer {
		parts = append(parts, "it started during the window")
	}
	if c.event != "" {
		parts = append(parts, "Kubernetes reported "+c.event)
	}
	if len(parts) == 0 {
		parts = append(parts, "its alert came first")
	}
	return fmt.Sprintf("%s (%s): %s.", c.service, category, strings.Join(parts, "; "))
}

func hasOwnSigns(c *candidate) bool {
	return c.errorOrig > 0 || c.errorLogs > 0 || c.selfSlow > 0 || c.event != ""
}

// deepestError: the failed span none of whose children failed: where the error starts.
func deepestError(t model.Trace) (model.Span, bool) {
	failedChild := map[string]bool{}
	for _, s := range t.Spans {
		if s.Error && s.ParentID != "" {
			failedChild[s.ParentID] = true
		}
	}
	var best model.Span
	found := false
	for _, s := range t.Spans {
		if s.Error && !failedChild[s.ID] && (!found || s.Start.Before(best.Start)) {
			best, found = s, true
		}
	}
	return best, found
}

// selfTimes: each service's own time in a trace, its spans' durations minus their children's.
func selfTimes(t model.Trace) map[string]time.Duration {
	children := map[string]time.Duration{}
	for _, s := range t.Spans {
		if s.ParentID != "" {
			children[s.ParentID] += s.Duration
		}
	}
	out := map[string]time.Duration{}
	for _, s := range t.Spans {
		if self := s.Duration - children[s.ID]; self > 0 {
			out[s.Service] += self
		}
	}
	return out
}

func eventKind(reason string) string {
	switch reason {
	case "OOMKilling", "OOMKilled":
		return "oom"
	case "BackOff", "CrashLoopBackOff", "Failed", "NodeNotReady", "Evicted":
		return "crash"
	case "Unhealthy":
		return "unhealthy"
	}
	return ""
}

func strength(kind string) int {
	return map[string]int{"": 0, "unhealthy": 1, "crash": 2, "oom": 3}[kind]
}

// serviceOfEvent: the service a Kubernetes event is about, from its object (pod/cart-7d9f8-x2k4p is cart's); a node's
// event, or one that names no service, is the platform's.
func serviceOfEvent(ch *model.Change, services []string) string {
	if ch.Service != "" && ch.Service != "platform" {
		return ch.Service
	}
	name := ch.Object
	if i := strings.Index(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	best := ""
	for _, s := range services {
		if strings.HasPrefix(name, s+"-") && len(s) > len(best) {
			best = s
		}
	}
	if best == "" {
		return "platform"
	}
	return best
}

func isError(level string) bool {
	switch strings.ToLower(level) {
	case "error", "fatal", "critical", "panic":
		return true
	}
	return false
}

func lastResolved(alerts []model.Alert) *time.Time {
	var last *time.Time
	for _, a := range alerts {
		if a.ResolvedAt == nil {
			return nil // one still fires: the cause still lasts
		}
		if last == nil || a.ResolvedAt.After(*last) {
			last = a.ResolvedAt
		}
	}
	return last
}

func deref(s *string) string {
	if s == nil {
		return "(not set)"
	}
	return *s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
