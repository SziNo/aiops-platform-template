// Package collect reads, for a time window, what the platform knows about an incident: metrics from Prometheus, logs
// from Loki, traces from Tempo, and what ran and changed from the Kubernetes API (with Argo CD's sync history).
// It fills the same model.Incident a recorded snapshot gives, so the live analysis runs the very pipeline that
// replay and score measure. Every source is optional: one that fails or is not configured becomes a warning, and the
// analysis goes on with the rest (an app without traces is still analyzed).
package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// maxResponse is the largest answer read from a source: a bigger one is an error, not a slow out-of-memory.
const maxResponse = 32 << 20

// Sources are the in-cluster addresses of the platform's stores ("" = that source is off).
type Sources struct {
	Prometheus string // http://kube-prometheus-stack-prometheus.monitoring.svc.cluster.local:9090
	Loki       string // http://loki.monitoring.svc.cluster.local:3100
	Tempo      string // http://tempo.aiops.svc.cluster.local:3200
	Kube       *Kube  // the Kubernetes API (nil = off)
}

// Limits keep a collection small enough for the pipeline and for the model's prompt.
type Limits struct {
	Logs       int           // at most this many error log lines
	Traces     int           // at most this many failed and this many slow traces
	SlowTrace  time.Duration // a trace this long or longer is "slow"
	Step       time.Duration // the metrics' resolution
	MaxSources time.Duration // how long one source may take
}

// DefaultLimits are sized for a small cluster: a few hundred lines and a few dozen traces per incident.
var DefaultLimits = Limits{Logs: 1000, Traces: 20, SlowTrace: time.Second, Step: 30 * time.Second, MaxSources: 30 * time.Second}

// Window is what to collect: a time range, and where (the namespaces and services the alerts name).
type Window struct {
	ID         string
	From, To   time.Time
	Namespaces []string
	Services   []string
}

// Collector reads every configured source.
type Collector struct {
	Sources Sources
	Limits  Limits
	HTTP    *http.Client
}

// New returns a collector with a plain HTTP client (the sources are inside the cluster, plain HTTP).
func New(s Sources, l Limits) *Collector {
	return &Collector{Sources: s, Limits: l, HTTP: &http.Client{Timeout: l.MaxSources}}
}

// Collect reads the window from every source. The incident is never nil; warnings say which sources failed.
func (c *Collector) Collect(ctx context.Context, w Window) (*model.Incident, []string) {
	inc := &model.Incident{ID: w.ID, From: w.From, To: w.To, Services: slices.Clone(w.Services)}
	var warnings []string
	warn := func(source string, err error) {
		warnings = append(warnings, fmt.Sprintf("%s: %v", source, err))
	}

	// Kubernetes first: its deployments name the services the other sources are asked about
	if c.Sources.Kube != nil {
		services, changes, err := c.Sources.Kube.Changes(ctx, w)
		if err != nil {
			warn("kubernetes", err)
		}
		inc.Changes = changes
		for _, s := range services {
			if !slices.Contains(inc.Services, s) {
				inc.Services = append(inc.Services, s)
			}
		}
	}
	slices.Sort(inc.Services)
	w.Services = inc.Services

	if c.Sources.Prometheus != "" {
		series, err := c.series(ctx, w)
		if err != nil {
			warn("prometheus", err)
		}
		inc.Series = series
	}
	if c.Sources.Loki != "" {
		logs, err := c.logs(ctx, w)
		if err != nil {
			warn("loki", err)
		}
		inc.Logs = logs
	}
	if c.Sources.Tempo != "" {
		traces, err := c.traces(ctx, w)
		if err != nil {
			warn("tempo", err)
		}
		inc.Traces = traces
	}
	return inc, warnings
}

// getJSON reads one JSON answer: a status other than 200, or an answer over maxResponse, is an error.
func getJSON(ctx context.Context, client *http.Client, rawURL string, header http.Header, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	for k, vals := range header {
		for _, val := range vals {
			req.Header.Add(k, val)
		}
	}
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(body) > maxResponse {
		return fmt.Errorf("%s: answer over %d MiB", redactURL(rawURL), maxResponse>>20)
	}
	if res.StatusCode != http.StatusOK {
		return &StatusError{Code: res.StatusCode, URL: redactURL(rawURL), Body: truncate(string(body), 200)}
	}
	return json.Unmarshal(body, v)
}

// StatusError is an answer with a status other than 200.
type StatusError struct {
	Code      int
	URL, Body string
}

func (e *StatusError) Error() string { return fmt.Sprintf("%s: status %d: %s", e.URL, e.Code, e.Body) }

// redactURL keeps the path, drops the query (a query can be long, and holds nothing a log needs).
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "the URL"
	}
	u.RawQuery = ""
	return u.String()
}

// regexAlternation is a|b|c with every name escaped for a Prometheus or Loki regular expression.
func regexAlternation(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, n := range names {
		quoted = append(quoted, regexpQuote(n))
	}
	return strings.Join(quoted, "|")
}

func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
