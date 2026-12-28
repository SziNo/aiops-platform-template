package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func get(t *testing.T, h http.HandlerFunc) int {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	return rec.Code
}

func TestHealthyChain(t *testing.T) {
	down := &service{name: "pricing", client: http.DefaultClient, log: quiet()}
	ds := httptest.NewServer(http.HandlerFunc(down.handle))
	defer ds.Close()
	up := &service{name: "cart", calls: []string{ds.URL}, client: http.DefaultClient, log: quiet()}
	if code := get(t, up.handle); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
}

func TestFaults(t *testing.T) {
	failing := &service{name: "pricing", errorRate: 1, message: "boom", client: http.DefaultClient, log: quiet()}
	if code := get(t, failing.handle); code != http.StatusInternalServerError {
		t.Fatalf("own fault: %d", code)
	}
	ds := httptest.NewServer(http.HandlerFunc(failing.handle))
	defer ds.Close()
	up := &service{name: "cart", calls: []string{ds.URL}, client: http.DefaultClient, log: quiet()}
	if code := get(t, up.handle); code != http.StatusBadGateway {
		t.Fatalf("downstream fault: %d", code)
	}
	slow := &service{name: "slow", latency: 120 * time.Millisecond, client: http.DefaultClient, log: quiet()}
	start := time.Now()
	get(t, slow.handle)
	if time.Since(start) < 120*time.Millisecond {
		t.Fatal("no latency added")
	}
}
