// Command analyzer is the AIOps platform's incident analyzer (docs/aiops/design.md).
//
//	analyzer replay -in <collection> [-set dev] -out <answers> [-method rules|naive|model] [model flags]
//	analyzer score  -in <collection> [-set dev] -answers <answers>
//	analyzer serve  [-listen :8080] [-keep 50] [source and model flags]   (the token in ANALYZER_WEBHOOK_TOKEN)
//	analyzer -version
//
// A collection is a folder of incident snapshots with their truth (docs/aiops/formats.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/collect"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/live"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/pipeline"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/run"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/webhook"
)

const usage = `usage:
  analyzer replay -in <collection> [-set dev|holdout] -out <answers> [-method rules|naive|model]
                  [-model-id eu.amazon.nova-lite-v1:0] [-region eu-west-1] [-max-calls 50]
  analyzer score  -in <collection> [-set dev|holdout] -answers <answers>
  analyzer serve  [-listen :8080] [-keep 50] [-prometheus URL] [-loki URL] [-tempo URL] [-kube-api URL]
                  [-settle 60s] [-lookback 30m] [-method rules|model] [-model-id ...] [-max-calls-per-hour 20]
                  [-record <dir>] [-keep-snapshots 30]
                  (the webhook token in ANALYZER_WEBHOOK_TOKEN)
  analyzer -version`

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "-version" || os.Args[1] == "--version") {
		fmt.Println(version.String())
		return
	}
	if len(os.Args) < 2 {
		fail(usage)
	}
	switch os.Args[1] {
	case "replay":
		fs := flag.NewFlagSet("replay", flag.ExitOnError)
		in := fs.String("in", "", "the collection of snapshots")
		set := fs.String("set", "", "dev or holdout (default: both)")
		out := fs.String("out", "", "the folder for the answers")
		method := fs.String("method", "rules", "rules, naive or model")
		modelID := fs.String("model-id", "eu.amazon.nova-lite-v1:0", "the Bedrock model or inference profile (model)")
		region := fs.String("region", "eu-west-1", "the AWS region of Bedrock (model)")
		maxCalls := fs.Int("max-calls", 50, "at most this many model calls; the rest is answered by the rules (model)")
		maxTokens := fs.Int("max-tokens", 800, "the longest answer, in tokens (model)")
		priceIn := fs.Float64("price-in", 0.06, "USD per million input tokens, for the cost report (Nova Lite's list price)")
		priceOut := fs.Float64("price-out", 0.24, "USD per million output tokens, for the cost report")
		_ = fs.Parse(os.Args[2:])
		if *in == "" || *out == "" {
			fail(usage)
		}
		ctx := context.Background()
		opt := run.Options{MaxCalls: *maxCalls, PriceIn: *priceIn, PriceOut: *priceOut}
		if *method == "model" {
			m, err := llm.NewBedrock(ctx, *region, *modelID, int32(min(*maxTokens, 4096))) // #nosec G115 -- capped above
			if err != nil {
				fail(err.Error())
			}
			opt.Model = m
		}
		if err := run.Replay(ctx, *in, *set, *out, *method, opt, os.Stderr); err != nil {
			fail(err.Error())
		}
	case "score":
		fs := flag.NewFlagSet("score", flag.ExitOnError)
		in := fs.String("in", "", "the collection of snapshots, with their truth")
		set := fs.String("set", "", "dev or holdout (default: both)")
		answers := fs.String("answers", "", "the folder of the answers")
		_ = fs.Parse(os.Args[2:])
		if *in == "" || *answers == "" {
			fail(usage)
		}
		if err := run.Score(*in, *set, *answers, os.Stdout); err != nil {
			fail(err.Error())
		}
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		listen := fs.String("listen", ":8080", "the address to listen on")
		keep := fs.Int("keep", 50, "how many notifications and diagnoses to keep for GET /recent and /diagnoses")
		var o serveOptions
		fs.StringVar(&o.sources.Prometheus, "prometheus", "", "Prometheus' URL (empty: no metrics)")
		fs.StringVar(&o.sources.Loki, "loki", "", "Loki's URL (empty: no logs)")
		fs.StringVar(&o.sources.Tempo, "tempo", "", "Tempo's URL (empty: no traces)")
		fs.StringVar(&o.kubeAPI, "kube-api", "", "the Kubernetes API, e.g. http://127.0.0.1:8001 through kubectl proxy (empty: in-cluster, or off outside a pod)")
		fs.DurationVar(&o.cfg.Settle, "settle", 60*time.Second, "wait this long after a group's first notification before analyzing it")
		fs.DurationVar(&o.cfg.Lookback, "lookback", 30*time.Minute, "collect from this long before the first alert")
		fs.DurationVar(&o.cfg.Timeout, "timeout", 2*time.Minute, "one analysis at most this long")
		fs.StringVar(&o.method, "method", "rules", "rules or model")
		fs.StringVar(&o.modelID, "model-id", "eu.amazon.nova-lite-v1:0", "the Bedrock model or inference profile (model)")
		fs.StringVar(&o.region, "region", os.Getenv("AWS_REGION"), "the AWS region of Bedrock (model; default: $AWS_REGION)")
		fs.IntVar(&o.cfg.MaxCallsPerHour, "max-calls-per-hour", 20, "the model's budget; beyond it the rules answer (model)")
		fs.IntVar(&o.maxTokens, "max-tokens", 800, "the longest answer, in tokens (model)")
		fs.Float64Var(&o.cfg.PriceIn, "price-in", 0.06, "USD per million input tokens, for the log line's cost")
		fs.Float64Var(&o.cfg.PriceOut, "price-out", 0.24, "USD per million output tokens")
		fs.StringVar(&o.cfg.RecordDir, "record", "", "save each analysis' snapshot and diagnosis here (empty: no recording)")
		fs.IntVar(&o.cfg.KeepSnapshots, "keep-snapshots", 30, "keep the newest this many recordings")
		_ = fs.Parse(os.Args[2:])
		o.cfg.Keep = *keep
		if err := serve(*listen, os.Getenv("ANALYZER_WEBHOOK_TOKEN"), *keep, o); err != nil {
			fail(err.Error())
		}
	default:
		fail(usage)
	}
}

// serveOptions are serve's flags beyond the listener.
type serveOptions struct {
	sources   collect.Sources
	kubeAPI   string
	cfg       live.Config
	method    string
	modelID   string
	region    string
	maxTokens int
}

// serve runs the webhook and the live analysis until SIGTERM (the kubelet stopping the pod) or SIGINT, then lets
// the requests in flight finish. Logs are JSON lines on stdout: Alloy collects them into Loki like any pod's.
func serve(listen, token string, keep int, o serveOptions) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	h, err := webhook.New(token, keep, log)
	if err != nil {
		return fmt.Errorf("ANALYZER_WEBHOOK_TOKEN: %w", err)
	}

	// The Kubernetes API: the given URL (kubectl proxy), or the pod's own service account, or none
	limits := collect.DefaultLimits
	switch {
	case o.kubeAPI != "":
		o.sources.Kube = &collect.Kube{API: o.kubeAPI, HTTP: &http.Client{Timeout: limits.MaxSources}}
	default:
		if k, err := collect.InCluster(limits.MaxSources); err == nil {
			o.sources.Kube = k
		} else {
			log.Warn("no Kubernetes source", "reason", err.Error())
		}
	}
	switch o.method {
	case "rules":
	case "model":
		m, err := llm.NewBedrock(context.Background(), o.region, o.modelID, int32(min(o.maxTokens, 4096))) // #nosec G115 -- capped
		if err != nil {
			return err
		}
		o.cfg.Model, o.cfg.Limits = m, pipeline.DefaultModelOptions
	default:
		return fmt.Errorf("-method must be rules or model, not %q", o.method)
	}
	analysis := live.New(o.cfg, collect.New(o.sources, limits), log)
	h.OnNotification(analysis.Notify)
	h.Route("/diagnoses", analysis.Diagnoses)
	if o.cfg.RecordDir != "" {
		h.Route("/snapshots", analysis.Snapshots)
		h.Route("/snapshots/{id}", analysis.Snapshot)
	}
	log.Info("live analysis", "method", o.method, "prometheus", o.sources.Prometheus != "", "loki", o.sources.Loki != "",
		"tempo", o.sources.Tempo != "", "kubernetes", o.sources.Kube != nil, "settle", o.cfg.Settle.String(),
		"record", o.cfg.RecordDir)

	srv := &http.Server{
		Addr:              listen,
		Handler:           h.Mux(),
		ReadHeaderTimeout: 5 * time.Second, // a slow client cannot hold a connection open for ever
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	errs := make(chan error, 1)
	go func() { errs <- srv.ListenAndServe() }()
	log.Info("listening", "address", listen, "version", version.String())
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	log.Info("stopping")
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(2)
}
