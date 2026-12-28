package collect

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// The AIOps layer's recording rules (modules/aiops/charts/aiops-alerts): the same numbers the general alerts use.
var recordedSeries = []string{
	"aiops:service_requests:rate5m",
	"aiops:service_errors:rate5m",
	"aiops:service_error_ratio:rate5m",
	"aiops:service_latency_p95:5m",
}

type promAnswer struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"` // [unix seconds (number), value (string)]
		} `json:"result"`
	} `json:"data"`
}

// series reads the recorded RED series of the window's namespaces (all of them when the alerts named none).
func (c *Collector) series(ctx context.Context, w Window) ([]model.Series, error) {
	selector := ""
	if len(w.Namespaces) > 0 {
		selector = fmt.Sprintf(`{k8s_namespace_name=~"%s"}`, regexAlternation(w.Namespaces))
	}
	var out []model.Series
	for _, name := range recordedSeries {
		q := url.Values{}
		q.Set("query", name+selector)
		q.Set("start", strconv.FormatInt(w.From.Unix(), 10))
		q.Set("end", strconv.FormatInt(w.To.Unix(), 10))
		q.Set("step", strconv.Itoa(int(c.Limits.Step.Seconds())))
		var a promAnswer
		if err := getJSON(ctx, c.HTTP, c.Sources.Prometheus+"/api/v1/query_range?"+q.Encode(), nil, &a); err != nil {
			return out, err
		}
		if a.Status != "success" {
			return out, fmt.Errorf("query %s: %s", name, a.Error)
		}
		for _, r := range a.Data.Result {
			s := model.Series{Name: name, Labels: map[string]string{}}
			for k, v := range r.Metric {
				if k != "__name__" {
					s.Labels[k] = v
				}
			}
			for _, pair := range r.Values {
				at, ok := pair[0].(float64)
				if !ok {
					continue
				}
				p := model.Point{Time: time.Unix(int64(at), 0).UTC()}
				if text, ok := pair[1].(string); ok {
					if v, err := strconv.ParseFloat(text, 64); err == nil && v == v { // v == v: not NaN
						p.Value = &v
					}
				}
				s.Points = append(s.Points, p)
			}
			out = append(out, s)
		}
	}
	return out, nil
}
