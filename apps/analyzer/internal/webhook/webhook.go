// Package webhook receives Alertmanager's notifications (its webhook receiver, payload version 4) and keeps the
// latest ones. This is the analyzer's door in the cluster: phase P5 starts a collection and an analysis from here.
package webhook

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// MaxBody is the largest notification accepted. Alertmanager sends every alert of a group in one request; a
// thousand alerts with their labels and annotations fit in well under a megabyte.
const MaxBody = 1 << 20

// Notification is Alertmanager's webhook payload, the fields the analyzer reads.
// https://prometheus.io/docs/alerting/latest/configuration/#webhook_config
type Notification struct {
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	Status            string            `json:"status"` // firing or resolved: the group's, not each alert's
	Receiver          string            `json:"receiver"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	TruncatedAlerts   int               `json:"truncatedAlerts"`
	Alerts            []Alert           `json:"alerts"`
}

// Alert is one alert of a notification.
type Alert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"` // the zero time (0001-01-01) while it fires
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
}

// Received is one notification as the analyzer keeps it: when it came, and its alerts in the analyzer's own shape.
type Received struct {
	At       time.Time     `json:"at"`
	GroupKey string        `json:"groupKey"`
	Status   string        `json:"status"`
	Alerts   []model.Alert `json:"alerts"`
}

// serviceLabels are the labels that name the service an alert is about, in this order: the platform's general
// alerts and most app rules use "service"; Kubernetes alerts name a container, a deployment or a job.
var serviceLabels = []string{"service", "service_name", "app", "container", "deployment", "job"}

// ToModel turns an Alertmanager alert into the analyzer's Alert (the same shape a snapshot's alerts.json gives).
func ToModel(a Alert) model.Alert {
	m := model.Alert{
		ID:      a.Fingerprint,
		Name:    a.Labels["alertname"],
		Labels:  a.Labels,
		FiredAt: a.StartsAt,
		Runbook: a.Annotations["runbook_url"],
	}
	for _, key := range serviceLabels {
		if v := a.Labels[key]; v != "" {
			m.Service = v
			break
		}
	}
	if a.Status == "resolved" && !a.EndsAt.IsZero() {
		ended := a.EndsAt
		m.ResolvedAt = &ended
	}
	return m
}

// Handler serves the webhook. Every request must carry the shared token (Authorization: Bearer <token>), the one
// Alertmanager reads from its mounted Secret: the cluster does not enforce NetworkPolicies, so the token is the check.
type Handler struct {
	token []byte
	keep  int
	log   *slog.Logger

	mu     sync.Mutex
	recent []Received // the newest last
	total  int

	hook   func(Received)              // called with every accepted notification (the live analysis)
	routes map[string]http.HandlerFunc // more token-protected routes (the live analysis' GET /diagnoses)
}

// OnNotification sets the function called with every accepted notification, after it is kept. It must not block:
// Alertmanager waits for the answer.
func (h *Handler) OnNotification(f func(Received)) { h.hook = f }

// Route adds a GET route that needs the token, like /recent.
func (h *Handler) Route(path string, f http.HandlerFunc) {
	if h.routes == nil {
		h.routes = map[string]http.HandlerFunc{}
	}
	h.routes[path] = f
}

// New returns a handler that accepts requests with this token and keeps the last keep notifications.
func New(token string, keep int, log *slog.Logger) (*Handler, error) {
	if len(token) < 16 {
		return nil, errors.New("the webhook token must be at least 16 characters")
	}
	if keep < 1 {
		keep = 1
	}
	return &Handler{token: []byte(token), keep: keep, log: log}, nil
}

// authorized compares the token in constant time: the time a wrong token takes tells nothing about the right one.
func (h *Handler) authorized(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), h.token) == 1
}

// Mux returns the analyzer's routes:
//
//	POST /alertmanager  a notification (token)
//	GET  /recent        the notifications kept, newest first (token): for a person, through kubectl port-forward
//	GET  /healthz       200 while the process runs (no token: the kubelet's probes)
func (h *Handler) Mux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /alertmanager", h.receive)
	mux.HandleFunc("GET /recent", h.list)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	for path, f := range h.routes {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			if !h.authorized(r) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			f(w, r)
		})
	}
	return mux
}

func (h *Handler) receive(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var n Notification
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody))
	if err := dec.Decode(&n); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "not an Alertmanager notification: "+err.Error(), http.StatusBadRequest)
		return
	}
	if n.Version != "4" {
		http.Error(w, fmt.Sprintf("payload version %q, expected 4", n.Version), http.StatusBadRequest)
		return
	}
	got := Received{At: time.Now().UTC(), GroupKey: n.GroupKey, Status: n.Status}
	for _, a := range n.Alerts {
		got.Alerts = append(got.Alerts, ToModel(a))
	}
	h.mu.Lock()
	h.recent = append(h.recent, got)
	if len(h.recent) > h.keep {
		h.recent = h.recent[len(h.recent)-h.keep:]
	}
	h.total++
	h.mu.Unlock()

	names := make([]string, 0, len(got.Alerts))
	for _, a := range got.Alerts {
		names = append(names, a.Name+"/"+a.Service)
	}
	sort.Strings(names)
	h.log.Info("notification", "status", n.Status, "alerts", len(n.Alerts), "truncated", n.TruncatedAlerts,
		"group", n.GroupLabels, "names", names)
	if h.hook != nil {
		h.hook(got)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	h.mu.Lock()
	out := make([]Received, len(h.recent))
	for i, got := range h.recent {
		out[len(h.recent)-1-i] = got
	}
	total := h.total
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"total": total, "recent": out})
}
