// Command demo is the AIOps platform's example workload (k8s/examples/aiops-demo): a few small HTTP services that
// call each other, and a load generator, so that the platform has something to trace, alert on and diagnose.
// Faults are switched on from outside, by the fault scenarios (scripts/aiops-scenario.sh), with no code change:
//
//	demo serve   NAME, PORT (8080), CALLS (comma-separated URLs called on every request),
//	             FAULT_ERROR_RATE (0..1), FAULT_LATENCY_MS, FAULT_MESSAGE,
//	             BALLAST_MB (memory held from the start: a realistic working set, so a lower limit OOM-kills it)
//	demo load    TARGET (URL), RPS (requests per second)
//
// It has no tracing code: Beyla traces it (the point of the platform). Its logs are JSON lines on stdout.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// defaultErrorRate is the error rate when FAULT_ERROR_RATE is not set: 0, or what the "faulty" image was built with
// (-ldflags -X main.defaultErrorRate=0.3), the stand-in for a bad release.
var defaultErrorRate = "0"

// ballast is the memory held for the life of the process (BALLAST_MB).
var ballast []byte

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: demo serve | demo load")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, log)
	case "load":
		err = load(ctx, log)
	default:
		err = errors.New("usage: demo serve | demo load")
	}
	if err != nil {
		log.Error("stopped", "error", err.Error())
		os.Exit(1)
	}
}

type service struct {
	name      string
	calls     []string
	errorRate float64
	latency   time.Duration
	message   string
	client    *http.Client
	log       *slog.Logger
}

func serve(ctx context.Context, log *slog.Logger) error {
	s := &service{
		name:    env("NAME", "demo"),
		message: env("FAULT_MESSAGE", "unexpected null price"),
		client:  &http.Client{Timeout: 5 * time.Second},
		log:     log,
	}
	for _, u := range strings.Split(os.Getenv("CALLS"), ",") {
		if u = strings.TrimSpace(u); u != "" {
			s.calls = append(s.calls, u)
		}
	}
	var err error
	if s.errorRate, err = strconv.ParseFloat(env("FAULT_ERROR_RATE", defaultErrorRate), 64); err != nil {
		return fmt.Errorf("FAULT_ERROR_RATE: %w", err)
	}
	ms, err := strconv.Atoi(env("FAULT_LATENCY_MS", "0"))
	if err != nil {
		return fmt.Errorf("FAULT_LATENCY_MS: %w", err)
	}
	s.latency = time.Duration(ms) * time.Millisecond
	mb, err := strconv.Atoi(env("BALLAST_MB", "0"))
	if err != nil || mb < 0 {
		return fmt.Errorf("BALLAST_MB must be a whole number of MiB")
	}
	ballast = make([]byte, mb<<20)
	for i := 0; i < len(ballast); i += 4096 {
		ballast[i] = 1 // touch every page, so the memory is really used, not only reserved
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /", s.handle)
	srv := &http.Server{Addr: ":" + env("PORT", "8080"), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	log.Info("listening", "service", s.name, "calls", s.calls, "error_rate", s.errorRate, "latency_ms", ms,
		"ballast_mb", len(ballast)>>20)
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// handle does a little work, calls its downstream services in turn, and fails as configured.
func (s *service) handle(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	time.Sleep(time.Duration(5+rand.IntN(15))*time.Millisecond + s.latency) // #nosec G404 -- not security
	for _, u := range s.calls {
		if err := s.call(r.Context(), u); err != nil {
			s.log.Error("downstream call failed", "service", s.name, "path", r.URL.Path, "downstream", u, "error", err.Error())
			http.Error(w, "downstream failed", http.StatusBadGateway)
			return
		}
	}
	if rand.Float64() < s.errorRate { // #nosec G404 -- not security
		s.log.Error(s.message, "service", s.name, "path", r.URL.Path, "status", http.StatusInternalServerError)
		http.Error(w, s.message, http.StatusInternalServerError)
		return
	}
	_, _ = fmt.Fprintf(w, "%s ok in %s\n", s.name, time.Since(start).Round(time.Millisecond))
}

func (s *service) call(ctx context.Context, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	res, err := s.client.Do(req) // #nosec G704 -- CALLS comes from the pod's own manifest, not from a request
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode >= 500 {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return nil
}

// load sends RPS requests a second to TARGET until stopped, and logs a summary every minute.
func load(ctx context.Context, log *slog.Logger) error {
	target := os.Getenv("TARGET")
	if target == "" {
		return errors.New("TARGET is required")
	}
	rps, err := strconv.ParseFloat(env("RPS", "5"), 64)
	if err != nil || rps <= 0 {
		return fmt.Errorf("RPS must be a positive number")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	tick := time.NewTicker(time.Duration(float64(time.Second) / rps))
	defer tick.Stop()
	report := time.NewTicker(time.Minute)
	defer report.Stop()
	ok, failed := 0, 0
	results := make(chan bool, 100)
	for {
		select {
		case <-ctx.Done():
			return nil
		case good := <-results:
			if good {
				ok++
			} else {
				failed++
			}
		case <-report.C:
			log.Info("load", "target", target, "ok", ok, "failed", failed)
			ok, failed = 0, 0
		case <-tick.C:
			go func() {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil) // #nosec G704 -- from the manifest
				if err != nil {
					results <- false
					return
				}
				res, err := client.Do(req) // #nosec G704 -- TARGET comes from the pod's own manifest
				if err != nil {
					results <- false
					return
				}
				_, _ = io.Copy(io.Discard, res.Body)
				_ = res.Body.Close()
				results <- res.StatusCode < 500
			}()
		}
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
