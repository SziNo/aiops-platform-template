package collect

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

type tempoSearch struct {
	Traces []struct {
		TraceID string `json:"traceID"`
	} `json:"traces"`
}

// otlpTrace is Tempo's trace in OTLP JSON: "batches" (the classic API) or "resourceSpans", maybe wrapped in "trace".
type otlpTrace struct {
	Trace         *otlpTrace          `json:"trace"`
	Batches       []otlpResourceSpans `json:"batches"`
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

type otlpResourceSpans struct {
	Resource struct {
		Attributes []otlpAttribute `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []struct {
		Spans []otlpSpan `json:"spans"`
	} `json:"scopeSpans"`
}

type otlpSpan struct {
	SpanID            string          `json:"spanId"`
	ParentSpanID      string          `json:"parentSpanId"`
	Name              string          `json:"name"`
	Kind              any             `json:"kind"` // "SPAN_KIND_SERVER" or 2
	StartTimeUnixNano string          `json:"startTimeUnixNano"`
	EndTimeUnixNano   string          `json:"endTimeUnixNano"`
	Attributes        []otlpAttribute `json:"attributes"`
	Status            struct {
		Code any `json:"code"` // "STATUS_CODE_ERROR" or 2
	} `json:"status"`
}

type otlpAttribute struct {
	Key   string         `json:"key"`
	Value map[string]any `json:"value"` // {"stringValue": "x"}, {"intValue": "3"} ...
}

// traces reads the window's failed and slow traces (TraceQL search, then each trace). The topology (who calls whom)
// and where errors start come from these.
func (c *Collector) traces(ctx context.Context, w Window) ([]model.Trace, error) {
	scope := ""
	if len(w.Namespaces) > 0 {
		scope = fmt.Sprintf(` && resource.k8s.namespace.name =~ "%s"`, regexAlternation(w.Namespaces))
	}
	searches := []struct{ why, query string }{
		{"failed", "{ status = error" + scope + " }"},
		{"slow", fmt.Sprintf("{ duration >= %dms%s }", c.Limits.SlowTrace.Milliseconds(), scope)},
	}
	var out []model.Trace
	seen := map[string]bool{}
	for _, s := range searches {
		q := url.Values{}
		q.Set("q", s.query)
		q.Set("start", strconv.FormatInt(w.From.Unix(), 10))
		q.Set("end", strconv.FormatInt(w.To.Unix(), 10))
		q.Set("limit", strconv.Itoa(c.Limits.Traces))
		var found tempoSearch
		if err := getJSON(ctx, c.HTTP, c.Sources.Tempo+"/api/search?"+q.Encode(), nil, &found); err != nil {
			return out, err
		}
		for _, t := range found.Traces {
			if seen[t.TraceID] || t.TraceID == "" {
				continue
			}
			seen[t.TraceID] = true
			var raw otlpTrace
			if err := getJSON(ctx, c.HTTP, c.Sources.Tempo+"/api/traces/"+url.PathEscape(t.TraceID), nil, &raw); err != nil {
				return out, err
			}
			out = append(out, model.Trace{ID: t.TraceID, Why: s.why, Spans: Spans(raw)})
		}
	}
	return out, nil
}

// Spans turns an OTLP JSON trace into the analyzer's spans.
func Spans(t otlpTrace) []model.Span {
	if t.Trace != nil {
		return Spans(*t.Trace)
	}
	var out []model.Span
	for _, rs := range append(t.Batches, t.ResourceSpans...) {
		service := ""
		for _, a := range rs.Resource.Attributes {
			if a.Key == "service.name" {
				service = attrString(a.Value)
			}
		}
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				start, _ := strconv.ParseInt(sp.StartTimeUnixNano, 10, 64)
				end, _ := strconv.ParseInt(sp.EndTimeUnixNano, 10, 64)
				s := model.Span{
					ID: spanID(sp.SpanID), ParentID: spanID(sp.ParentSpanID), Service: service, Name: sp.Name,
					Kind:  enumName(sp.Kind, "SPAN_KIND_", []string{"unspecified", "internal", "server", "client", "producer", "consumer"}),
					Start: time.Unix(0, start).UTC(), Duration: time.Duration(end - start),
					Error: enumName(sp.Status.Code, "STATUS_CODE_", []string{"unset", "ok", "error"}) == "error",
				}
				if len(sp.Attributes) > 0 {
					s.Attributes = map[string]any{}
					for _, a := range sp.Attributes {
						s.Attributes[a.Key] = attrString(a.Value)
					}
				}
				out = append(out, s)
			}
		}
	}
	return out
}

// spanID: OTLP JSON from Tempo carries ids in base64; the analyzer, like Tempo's UI, uses hex. Hex stays hex.
func spanID(id string) string {
	if id == "" {
		return ""
	}
	if _, err := hex.DecodeString(id); err == nil && (len(id) == 16 || len(id) == 32) {
		return strings.ToLower(id)
	}
	if b, err := base64.StdEncoding.DecodeString(id); err == nil {
		return hex.EncodeToString(b)
	}
	return id
}

// enumName reads an OTLP enum given as its name ("SPAN_KIND_SERVER") or its number (2).
func enumName(v any, prefix string, names []string) string {
	switch x := v.(type) {
	case string:
		return strings.ToLower(strings.TrimPrefix(x, prefix))
	case float64:
		if i := int(x); i >= 0 && i < len(names) {
			return names[i]
		}
	}
	return ""
}

func attrString(v map[string]any) string {
	for _, val := range v {
		switch x := val.(type) {
		case string:
			return x
		default:
			b, _ := json.Marshal(x)
			return string(b)
		}
	}
	return ""
}
