package collect

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

var (
	t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) // the window starts
	w  = Window{ID: "live-1", From: t0, To: t0.Add(40 * time.Minute), Namespaces: []string{"shop"}}
)

// fake answers like Prometheus, Loki, Tempo and the Kubernetes API, for one incident: cart got version 1.5.0 at
// 10:20 (its errors start then, in its logs and traces), then a rollback at 10:30; payments was OOM-killed.
func fake(t *testing.T) *httptest.Server {
	t.Helper()
	at := func(m int) string { return t0.Add(time.Duration(m) * time.Minute).Format(time.RFC3339) }
	answers := map[string]any{
		"/api/v1/query_range": map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []any{
			map[string]any{"metric": map[string]string{"__name__": "x", "service": "cart", "k8s_namespace_name": "shop"},
				"values": []any{[]any{float64(t0.Unix()), "0.5"}, []any{float64(t0.Unix() + 30), "NaN"}}},
		}}},
		"/loki/api/v1/query_range": map[string]any{"status": "success", "data": map[string]any{"result": []any{
			map[string]any{"stream": map[string]string{"namespace": "shop", "app": "cart", "container": "cart"},
				"values": [][2]string{
					{nsAt(t0.Add(21 * time.Minute)), `{"level":"ERROR","msg":"unexpected null price","trace_id":"abc"}`},
					{nsAt(t0.Add(22 * time.Minute)), `time=x level=error msg="price lookup failed" trace_id=def`},
				}},
			map[string]any{"stream": map[string]string{"namespace": "shop", "container": "payments"},
				"values": [][2]string{{nsAt(t0.Add(25 * time.Minute)), `panic: runtime error: index out of range`}}},
		}}},
		"/api/search": map[string]any{"traces": []any{map[string]string{"traceID": "0af7651916cd43dd8448eb211c80319c"}}},
		"/api/traces/0af7651916cd43dd8448eb211c80319c": map[string]any{"batches": []any{
			map[string]any{"resource": map[string]any{"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "frontend"}}}},
				"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{"spanId": "AAAAAAAAAAE=", "name": "GET /cart", "kind": "SPAN_KIND_SERVER",
					"startTimeUnixNano": nsAt(t0.Add(21 * time.Minute)), "endTimeUnixNano": nsAt(t0.Add(21*time.Minute + time.Second)), "status": map[string]any{"code": "STATUS_CODE_ERROR"}}}}}},
			map[string]any{"resource": map[string]any{"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "cart"}}}},
				"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{"spanId": "AAAAAAAAAAI=", "parentSpanId": "AAAAAAAAAAE=", "name": "price", "kind": float64(2),
					"startTimeUnixNano": nsAt(t0.Add(21 * time.Minute)), "endTimeUnixNano": nsAt(t0.Add(21*time.Minute + 500*time.Millisecond)), "status": map[string]any{"code": float64(2)},
					"attributes": []any{map[string]any{"key": "http.status_code", "value": map[string]any{"intValue": "500"}}}}}}}},
		}},
		"/apis/apps/v1/namespaces/shop/deployments": map[string]any{"items": []any{
			map[string]any{"metadata": map[string]any{"name": "cart", "creationTimestamp": "2026-12-01T00:00:00Z"},
				"status": map[string]any{"conditions": []any{map[string]any{"type": "Progressing", "reason": "NewReplicaSetAvailable", "lastUpdateTime": at(30)}}}},
			map[string]any{"metadata": map[string]any{"name": "payments", "creationTimestamp": "2026-12-01T00:00:00Z"}},
			map[string]any{"metadata": map[string]any{"name": "promo", "creationTimestamp": at(5)}},
		}},
		"/apis/apps/v1/namespaces/shop/replicasets": map[string]any{"items": []any{
			rs("cart-a", "cart", 1, "2026-12-01T00:00:00Z", "ghcr.io/x/cart:1.4.2", "a"),
			rs("cart-b", "cart", 2, at(20), "ghcr.io/x/cart:1.5.0", "b"),
			rs("cart-a", "cart", 3, "2026-12-01T00:00:00Z", "ghcr.io/x/cart:1.4.2", "a"), // the rollback reuses cart-a
			rs("payments-a", "payments", 1, "2026-12-01T00:00:00Z", "ghcr.io/x/payments:2.0.0", "p"),
			rs("promo-a", "promo", 1, at(5), "ghcr.io/x/promo:0.1.0", "q"),
		}},
		"/api/v1/namespaces/shop/events": map[string]any{"items": []any{
			map[string]any{"reason": "Unhealthy", "message": "Readiness probe failed", "lastTimestamp": at(23), "involvedObject": map[string]string{"kind": "Pod", "name": "cart-b-x1"}},
			map[string]any{"reason": "Scheduled", "message": "old", "lastTimestamp": "2026-12-27T00:00:00Z", "involvedObject": map[string]string{"kind": "Pod", "name": "cart-a-x1"}},
		}},
		"/api/v1/namespaces/shop/pods": map[string]any{"items": []any{
			map[string]any{"metadata": map[string]any{"name": "payments-p-z9"}, "status": map[string]any{"containerStatuses": []any{
				map[string]any{"name": "payments", "lastState": map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": 137, "finishedAt": at(25)}}}}}},
		}},
		"/api/v1/events": map[string]any{"items": []any{}},
		"/apis/argoproj.io/v1alpha1/applications": map[string]any{"items": []any{
			map[string]any{"spec": map[string]any{"destination": map[string]any{"namespace": "shop"}},
				"status": map[string]any{"history": []any{map[string]any{"revision": "1234567890abcdef1234", "deployedAt": t0.Add(20*time.Minute - 20*time.Second).Format(time.RFC3339)}}}},
		}},
	}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		a, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		if r.URL.Path == "/apis/apps/v1/namespaces/shop/deployments" && r.Header.Get("Authorization") != "Bearer kube-token" {
			http.Error(rw, "no token", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(rw).Encode(a)
	}))
	t.Cleanup(s.Close)
	return s
}

func rs(name, owner string, revision int, created, image, hash string) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"name": name, "creationTimestamp": created,
			"annotations":     map[string]string{"deployment.kubernetes.io/revision": itoa(revision)},
			"labels":          map[string]string{"pod-template-hash": hash},
			"ownerReferences": []any{map[string]string{"kind": "Deployment", "name": owner}}},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]string{"name": owner, "image": image}}}}},
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func nsAt(t time.Time) string { b, _ := json.Marshal(t.UnixNano()); return string(b) }

func collector(t *testing.T) *Collector {
	t.Helper()
	s := fake(t)
	token := t.TempDir() + "/token"
	if err := writeFile(token, "kube-token\n"); err != nil {
		t.Fatal(err)
	}
	return New(Sources{Prometheus: s.URL, Loki: s.URL, Tempo: s.URL, Kube: &Kube{API: s.URL, TokenFile: token, HTTP: s.Client()}}, DefaultLimits)
}

func TestCollectFillsTheIncident(t *testing.T) {
	inc, warnings := collector(t).Collect(context.Background(), w)
	if len(warnings) > 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if strings.Join(inc.Services, ",") != "cart,payments,promo" {
		t.Fatalf("services %v", inc.Services)
	}
	if len(inc.Series) != 4 || inc.Series[0].Labels["service"] != "cart" || *inc.Series[0].Points[0].Value != 0.5 ||
		inc.Series[0].Points[1].Value != nil || inc.Series[0].Labels["__name__"] != "" {
		t.Fatalf("series %+v", inc.Series)
	}
	if len(inc.Logs) != 3 || inc.Logs[0].Level != "error" || inc.Logs[0].Message != "unexpected null price" ||
		inc.Logs[0].TraceID != "abc" || inc.Logs[1].Message != "price lookup failed" || inc.Logs[2].Service != "payments" ||
		inc.Logs[2].Level != "panic" {
		t.Fatalf("logs %+v", inc.Logs)
	}
	if len(inc.Traces) != 1 || inc.Traces[0].Why != "failed" || len(inc.Traces[0].Spans) != 2 {
		t.Fatalf("traces %+v", inc.Traces)
	}
	sp := inc.Traces[0].Spans[1]
	if sp.Service != "cart" || sp.ID != "0000000000000002" || sp.ParentID != "0000000000000001" || sp.Kind != "server" ||
		!sp.Error || sp.Duration != 500*time.Millisecond || sp.Attributes["http.status_code"] != "500" {
		t.Fatalf("span %+v", sp)
	}
}

func TestChangesFromTheReplicaSets(t *testing.T) {
	inc, _ := collector(t).Collect(context.Background(), w)
	byKind := map[string][]model.Change{}
	for _, c := range inc.Changes {
		byKind[c.Kind+"/"+c.Service] = append(byKind[c.Kind+"/"+c.Service], c)
	}
	if r := byKind["running/cart"]; len(r) != 1 || r[0].Version != "1.4.2" {
		t.Fatalf("cart running %+v", r)
	}
	d := byKind["deploy/cart"]
	if len(d) != 1 || !d[0].Time.Equal(t0.Add(20*time.Minute)) || d[0].Setting != "version" || *d[0].From != "1.4.2" ||
		*d[0].To != "1.5.0" || d[0].Commit != "1234567890ab" {
		t.Fatalf("cart deploy %+v", d)
	}
	rb := byKind["rollback/cart"]
	if len(rb) != 1 || !rb[0].Time.Equal(t0.Add(30*time.Minute)) || *rb[0].To != "1.4.2" {
		t.Fatalf("cart rollback %+v", rb)
	}
	if s := byKind["start/promo"]; len(s) != 1 {
		t.Fatalf("promo start %+v", s)
	}
	events := byKind["event/"]
	if len(events) != 2 || events[0].Reason != "Unhealthy" || events[0].Object != "Pod/cart-b-x1" ||
		events[1].Reason != "OOMKilled" || events[1].Object != "Pod/payments-p-z9" {
		t.Fatalf("events %+v", events)
	}
	for i := 1; i < len(inc.Changes); i++ {
		if inc.Changes[i].Time.Before(inc.Changes[i-1].Time) {
			t.Fatal("changes not in time order")
		}
	}
}

func TestAFailingSourceIsAWarning(t *testing.T) {
	c := collector(t)
	c.Sources.Tempo = c.Sources.Tempo + "/nothing-here"
	inc, warnings := c.Collect(context.Background(), w)
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "tempo: ") || !strings.Contains(warnings[0], "status 404") {
		t.Fatalf("warnings %v", warnings)
	}
	if len(inc.Logs) == 0 || len(inc.Changes) == 0 {
		t.Fatal("the other sources were dropped too")
	}
}

func TestParseLine(t *testing.T) {
	for line, want := range map[string][2]string{
		`{"severity":"WARNING","message":"slow"}`:           {"warn", "slow"},
		`level=err msg="db down" x=1`:                       {"error", "db down"},
		`2026-12-28 10:00:01 ERROR OrderService - no stock`: {"error", `2026-12-28 10:00:01 ERROR OrderService - no stock`},
		`Traceback (most recent call last):`:                {"", `Traceback (most recent call last):`},
		`{"not json`:                                        {"", `{"not json`},
	} {
		l := ParseLine(line)
		if l.Level != want[0] || l.Message != want[1] {
			t.Errorf("%s: got %q %q", line, l.Level, l.Message)
		}
	}
}

func TestRegexQuoting(t *testing.T) {
	if got := regexAlternation([]string{"shop", "a.b"}); got != `shop|a\.b` {
		t.Fatal(got)
	}
}
