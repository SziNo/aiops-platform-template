package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const token = "0123456789abcdef-test"

// A notification as Alertmanager sends it: one firing general alert, one resolved Kubernetes alert.
const notification = `{
  "version": "4", "groupKey": "{}:{namespace=\"shop\"}", "status": "firing", "receiver": "aiops-analyzer",
  "groupLabels": {"namespace": "shop"}, "commonLabels": {}, "commonAnnotations": {}, "externalURL": "http://am",
  "truncatedAlerts": 0,
  "alerts": [
    {"status": "firing", "labels": {"alertname": "AIOpsServiceErrors", "service": "cart", "k8s_namespace_name": "shop"},
     "annotations": {"runbook_url": "https://example.com/rb"}, "startsAt": "2026-12-28T10:00:00Z",
     "endsAt": "0001-01-01T00:00:00Z", "fingerprint": "aaa"},
    {"status": "resolved", "labels": {"alertname": "KubePodCrashLooping", "container": "payments", "namespace": "shop"},
     "annotations": {}, "startsAt": "2026-12-28T09:50:00Z", "endsAt": "2026-12-28T09:58:00Z", "fingerprint": "bbb"}
  ]
}`

func server(t *testing.T) (*Handler, *httptest.Server) {
	t.Helper()
	h, err := New(token, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(h.Mux())
	t.Cleanup(s.Close)
	return h, s
}

func post(t *testing.T, s *httptest.Server, auth, body string) int {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/alertmanager", strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestReceiveKeepsTheAlertsInTheAnalyzersShape(t *testing.T) {
	h, s := server(t)
	if code := post(t, s, "Bearer "+token, notification); code != http.StatusNoContent {
		t.Fatalf("status %d", code)
	}
	got := h.recent[0].Alerts
	if len(got) != 2 {
		t.Fatalf("%d alerts", len(got))
	}
	if got[0].Name != "AIOpsServiceErrors" || got[0].Service != "cart" || got[0].ResolvedAt != nil ||
		got[0].Runbook != "https://example.com/rb" || got[0].ID != "aaa" {
		t.Fatalf("first alert: %+v", got[0])
	}
	if got[1].Service != "payments" || got[1].ResolvedAt == nil {
		t.Fatalf("second alert: %+v", got[1])
	}
}

func TestTheTokenIsRequired(t *testing.T) {
	h, s := server(t)
	for _, auth := range []string{"", "Bearer wrong-token-0000000", token, "Basic " + token} {
		if code := post(t, s, auth, notification); code != http.StatusUnauthorized {
			t.Fatalf("auth %q: status %d", auth, code)
		}
	}
	if len(h.recent) != 0 {
		t.Fatal("an unauthorized notification was kept")
	}
	res, err := http.Get(s.URL + "/recent") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/recent without a token: %d", res.StatusCode)
	}
}

func TestBadPayloads(t *testing.T) {
	_, s := server(t)
	for name, body := range map[string]string{
		"not JSON":      "hello",
		"wrong version": strings.Replace(notification, `"version": "4"`, `"version": "3"`, 1),
	} {
		if code := post(t, s, "Bearer "+token, body); code != http.StatusBadRequest {
			t.Fatalf("%s: status %d", name, code)
		}
	}
	big := `{"version":"4","alerts":[],"pad":"` + strings.Repeat("x", MaxBody) + `"}`
	if code := post(t, s, "Bearer "+token, big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too large: status %d", code)
	}
}

func TestRecentKeepsTheNewestFirst(t *testing.T) {
	_, s := server(t)
	for _, status := range []string{"one", "two", "three"} {
		body := strings.Replace(notification, `"status": "firing", "receiver"`, `"status": "`+status+`", "receiver"`, 1)
		if code := post(t, s, "Bearer "+token, body); code != http.StatusNoContent {
			t.Fatalf("status %d", code)
		}
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL+"/recent", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Total  int        `json:"total"`
		Recent []Received `json:"recent"`
	}
	b, _ := io.ReadAll(res.Body)
	if err := json.NewDecoder(bytes.NewReader(b)).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 3 || len(out.Recent) != 2 || out.Recent[0].Status != "three" || out.Recent[1].Status != "two" {
		t.Fatalf("got %s", b)
	}
}

func TestHealthNeedsNoToken(t *testing.T) {
	_, s := server(t)
	res, err := http.Get(s.URL + "/healthz") //nolint:noctx // a test
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestShortTokenRefused(t *testing.T) {
	if _, err := New("short", 1, slog.Default()); err == nil {
		t.Fatal("a short token was accepted")
	}
}

func TestTheHookAndTheExtraRoutes(t *testing.T) {
	h, err := New(token, 2, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var got []Received
	h.OnNotification(func(r Received) { got = append(got, r) })
	h.Route("/diagnoses", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "[]") })
	s := httptest.NewServer(h.Mux())
	t.Cleanup(s.Close)

	if code := post(t, s, "Bearer "+token, notification); code != http.StatusNoContent {
		t.Fatalf("status %d", code)
	}
	if code := post(t, s, "", notification); code != http.StatusUnauthorized {
		t.Fatalf("status %d", code)
	}
	if len(got) != 1 || len(got[0].Alerts) != 2 {
		t.Fatalf("the hook got %+v", got)
	}
	for auth, want := range map[string]int{"": http.StatusUnauthorized, "Bearer " + token: http.StatusOK} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL+"/diagnoses", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("/diagnoses with %q: %d", auth, res.StatusCode)
		}
	}
}
