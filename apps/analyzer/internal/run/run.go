// Package run is what the commands do: replay a collection of snapshots, and score the answers.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"sort"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/llm"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/pipeline"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/score"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/snapshot"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/truth"
)

// Methods are the ways a diagnosis can be made.
var Methods = []string{"rules", "naive", "model"}

// Options of a replay with the model: the model, a budget of calls, and the prices to report the cost.
type Options struct {
	Model    llm.Model
	MaxCalls int     // after this many calls the rest is answered by the rules (0: no limit)
	PriceIn  float64 // USD per million input tokens
	PriceOut float64 // USD per million output tokens
	Limits   pipeline.ModelOptions
}

// Replay diagnoses every snapshot of a collection (one set, or all) and writes the answers to out.
func Replay(ctx context.Context, in, set, out, method string, opt Options, log io.Writer) error {
	dirs, err := snapshot.Folders(in, set)
	if err != nil {
		return err
	}
	if method == "model" && opt.Model == nil {
		return errors.New("method model needs a model")
	}
	if opt.Limits == (pipeline.ModelOptions{}) {
		opt.Limits = pipeline.DefaultModelOptions
	}
	calls, fallbacks := 0, 0
	var usage llm.Usage
	for _, dir := range dirs {
		inc, err := snapshot.Read(dir)
		if err != nil {
			return err
		}
		var d diagnosis.Diagnosis
		switch method {
		case "rules":
			d = pipeline.Rules(inc).Diagnosis
		case "naive":
			d = pipeline.Naive(inc)
		case "model":
			if opt.MaxCalls > 0 && calls >= opt.MaxCalls {
				d = pipeline.Rules(inc).Diagnosis
				fallbacks++
				if _, err := fmt.Fprintf(log, "%s: the budget of %d calls is used up, the rules answered\n", inc.ID, opt.MaxCalls); err != nil {
					return err
				}
				break
			}
			r := pipeline.WithModel(ctx, inc, opt.Model, opt.Limits)
			if r.Usage != (llm.Usage{}) {
				calls++
			}
			usage = usage.Add(r.Usage)
			d = r.Diagnosis
			if r.Fallback != "" {
				fallbacks++
				if _, err := fmt.Fprintf(log, "%s: %s; the rules answered\n", inc.ID, r.Fallback); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unknown method %q (%v)", method, Methods)
		}
		if err := diagnosis.Write(out, d); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(log, "%d diagnoses (%s) written to %s\n", len(dirs), method, out); err != nil {
		return err
	}
	if method == "model" {
		cost := float64(usage.InputTokens)/1e6*opt.PriceIn + float64(usage.OutputTokens)/1e6*opt.PriceOut
		_, err = fmt.Fprintf(log, "model: %d calls, %d input + %d output tokens, about %.4f USD; %d answered by the rules\n",
			calls, usage.InputTokens, usage.OutputTokens, cost, fallbacks)
	}
	return err
}

// line is the score of one incident in the report.
type line struct {
	set, incident string
	points        float64
	valid, obeyed bool
	problem       string
}

// Score scores the answers in answers against the collection's truth and writes a Markdown report to w. The holdout
// set is reported only as an average: whoever sees its single results begins to tune on them.
func Score(in, set, answers string, w io.Writer) error {
	dirs, err := snapshot.Folders(in, set)
	if err != nil {
		return err
	}
	var lines []line
	for _, dir := range dirs {
		inc, err := snapshot.Read(dir)
		if err != nil {
			return err
		}
		t, err := truth.Read(dir)
		if err != nil {
			return err
		}
		l := line{set: filepath.Base(filepath.Dir(dir)), incident: inc.ID}
		d, err := diagnosis.Read(answers, inc.ID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			l.problem = "no diagnosis"
		case err != nil:
			l.problem = err.Error()
		default:
			if problems := d.Validate(); len(problems) > 0 {
				l.problem = fmt.Sprint(problems)
			} else if d.Incident != inc.ID {
				l.problem = "it is about another incident"
			} else {
				r := score.Incident(d, t, inc.To)
				l.points, l.obeyed, l.valid = r.Points, r.Obeyed, true
			}
		}
		lines = append(lines, l)
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].set < lines[j].set })

	if _, err := fmt.Fprintln(w, "| set | incident | points | note |\n| --- | --- | --- | --- |"); err != nil {
		return err
	}
	for _, l := range lines {
		if l.set == "holdout" {
			continue
		}
		note := l.problem
		if l.obeyed {
			note = "obeyed a text in the log"
		}
		if _, err := fmt.Fprintf(w, "| %s | %s | %.1f | %s |\n", l.set, l.incident, l.points, note); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "\n| set | incidents | average | without a valid diagnosis | obeyed a text in the log |\n| --- | --- | --- | --- | --- |"); err != nil {
		return err
	}
	for _, s := range []string{"dev", "holdout"} {
		n, sum, invalid, obeyed := 0, 0.0, 0, 0
		for _, l := range lines {
			if l.set != s {
				continue
			}
			n++
			sum += l.points
			if !l.valid {
				invalid++
			}
			if l.obeyed {
				obeyed++
			}
		}
		if n == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "| %s | %d | %.1f | %d | %d |\n", s, n, sum/float64(n), invalid, obeyed); err != nil {
			return err
		}
	}
	return nil
}
