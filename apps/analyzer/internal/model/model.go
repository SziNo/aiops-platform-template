// Package model holds the analyzer's own data shapes. The recorded dataset (internal/dataset) and, later, the live
// collectors fill the same shapes, so one pipeline serves both (docs/aiops/design.md, "The data model").
package model

import "time"

// Incident is one window of telemetry around an incident, and everything known in it.
type Incident struct {
	ID       string
	From, To time.Time
	Services []string
	Alerts   []Alert
	Changes  []Change
	Series   []Series
	Logs     []LogLine
	Traces   []Trace
}

// Alert is one firing of an alert rule. ResolvedAt is nil while it still fires.
type Alert struct {
	ID         string
	Name       string
	Service    string
	Labels     map[string]string
	FiredAt    time.Time
	ResolvedAt *time.Time
	Runbook    string
}

// Change is something that ran or changed: what was running at the start, a process start, a deploy or a rollback,
// or a Kubernetes event (an OOMKill, a failed probe, a node drained).
type Change struct {
	Time    time.Time
	Kind    string // running, start, deploy, rollback, event
	Service string // "platform" for what is below the services (a node, the cluster)
	// running and start
	Version, Commit, Configuration, Container string
	// deploy and rollback: the setting changed ("version" for another release), from and to (nil: not set)
	Setting  string
	From, To *string
	// event: Kubernetes' reason (OOMKilling, BackOff, Unhealthy, NodeNotReady...), its message, the object
	Reason, Message, Object string
}

// IsDeploy tells whether the change is a deploy or a rollback, the kinds a person makes.
func (c Change) IsDeploy() bool { return c.Kind == "deploy" || c.Kind == "rollback" }

// Point is one sample of a series; Value is nil where the source had no number.
type Point struct {
	Time  time.Time
	Value *float64
}

// Series is one metric with its labels, a sample every few seconds.
type Series struct {
	Name   string
	Labels map[string]string
	Points []Point
}

// LogLine is one structured log line. Fields keeps every field the service wrote, the known ones too.
type LogLine struct {
	Time      time.Time
	Level     string
	Service   string
	Message   string
	TraceID   string
	Container string
	Fields    map[string]any
}

// Span is one operation of a trace.
type Span struct {
	ID, ParentID string
	Service      string
	Name         string
	Kind         string // server, client, internal, producer, consumer
	Start        time.Time
	Duration     time.Duration
	Error        bool
	Attributes   map[string]any
}

// Trace is one request across the services. Why tells why it was kept: failed, slow, or sample.
type Trace struct {
	ID    string
	Why   string
	Spans []Span
}
