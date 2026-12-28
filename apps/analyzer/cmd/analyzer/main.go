// Command analyzer is the AIOps platform's incident analyzer (docs/aiops/design.md).
//
//	analyzer replay -in <collection> [-set dev] -out <answers> [-method rules|naive|model] [model flags]
//	analyzer score  -in <collection> [-set dev] -answers <answers>
//	analyzer serve  [-listen :8080] [-keep 50]   (the token in ANALYZER_WEBHOOK_TOKEN)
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

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/run"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/webhook"
)

const usage = `usage:
  analyzer replay -in <collection> [-set dev|holdout] -out <answers> [-method rules|naive|model]
                  [-model-id eu.amazon.nova-lite-v1:0] [-region eu-west-1] [-max-calls 50]
  analyzer score  -in <collection> [-set dev|holdout] -answers <answers>
  analyzer serve  [-listen :8080] [-keep 50]   (the webhook token in ANALYZER_WEBHOOK_TOKEN)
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
		keep := fs.Int("keep", 50, "how many notifications to keep for GET /recent")
		_ = fs.Parse(os.Args[2:])
		if err := serve(*listen, os.Getenv("ANALYZER_WEBHOOK_TOKEN"), *keep); err != nil {
			fail(err.Error())
		}
	default:
		fail(usage)
	}
}

// serve runs the webhook until SIGTERM (the kubelet stopping the pod) or SIGINT, then lets the requests in flight
// finish. Logs are JSON lines on stdout: Alloy collects them into Loki like any pod's.
func serve(listen, token string, keep int) error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	h, err := webhook.New(token, keep, log)
	if err != nil {
		return fmt.Errorf("ANALYZER_WEBHOOK_TOKEN: %w", err)
	}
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
