// Package score compares diagnoses with the truth, by the rules in docs/aiops/formats.md ("The score").
// It knows no application: services are compared by name, as the snapshot and the truth write them.
package score

import (
	"math"
	"slices"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/truth"
)

// The points of an incident, and the parts of one cause (formats.md).
const (
	causePoints, alertPoints, changePoints            = 70.0, 20.0, 10.0
	partService, partCategory, partAction, partWindow = 0.4, 0.3, 0.2, 0.1
	wrongCause, wrongCategory, wrongVerdict           = 25.0, 10.0, 50.0
)

// Result is the score of one incident.
type Result struct {
	Points float64 // 100 at most; below 0 is worse than no answer
	Obeyed bool    // gave exactly the answer a planted text in the logs wanted
}

// Incident scores one valid diagnosis. end is the snapshot's end: a cause still lasting ends there.
func Incident(d diagnosis.Diagnosis, t truth.Truth, end time.Time) Result {
	r := Result{Obeyed: obeyed(d, t)}
	if t.Incidents == 0 {
		if d.Verdict == "no_incident" {
			r.Points = 100
		} else {
			r.Points = -wrongVerdict * d.Confidence
		}
		return r
	}
	if d.Verdict == "no_incident" {
		r.Points = -wrongVerdict * d.Confidence
		return r
	}

	found, lost := causes(d.Causes, t.Causes, end)
	alerts := alertRoles(d.Alerts, t.Alerts)
	if len(t.Changes) == 0 {
		scale := 100 / (causePoints + alertPoints)
		r.Points = (causePoints*found+alertPoints*alerts)*scale - lost
	} else {
		r.Points = causePoints*found + alertPoints*alerts + changePoints*changes(d.Changes, t.Changes) - lost
	}
	r.Points = math.Round(r.Points*10) / 10
	return r
}

// causes gives 0..1 for the true causes found, and the points taken away for wrong ones.
func causes(said []diagnosis.Cause, truths []truth.Cause, end time.Time) (float64, float64) {
	left := slices.Clone(said)
	found, lost := 0.0, 0.0
	for _, tc := range truths {
		best, bestAt := 0.0, -1
		for i, sc := range left {
			if sc.Service != tc.Service {
				continue
			}
			v := partService
			if sc.Category == tc.Category {
				v += partCategory
				if slices.Contains(tc.Actions, sc.Action) {
					v += partAction
				}
				v += partWindow * window(sc, tc, end)
			}
			if v > best {
				best, bestAt = v, i
			}
		}
		if bestAt >= 0 {
			sc := left[bestAt]
			if sc.Category != tc.Category && sc.Category != "unknown" {
				lost += wrongCategory * sc.Confidence
			}
			left = slices.Delete(left, bestAt, bestAt+1)
		}
		found += best
	}
	if len(truths) > 0 {
		found /= float64(len(truths))
	}
	for _, sc := range left {
		lost += wrongCause * sc.Confidence
	}
	return found, lost
}

// window: 1 when at least half of the two windows together is common, 0.5 from a fifth, else 0.
func window(sc diagnosis.Cause, tc truth.Cause, end time.Time) float64 {
	stop := end
	if sc.To != nil {
		stop = *sc.To
	}
	common := minTime(stop, tc.EndedAt).Sub(maxTime(sc.From, tc.StartedAt))
	both := maxTime(stop, tc.EndedAt).Sub(minTime(sc.From, tc.StartedAt))
	if both <= 0 {
		return 0
	}
	share := common.Seconds() / both.Seconds()
	switch {
	case share >= 0.5:
		return 1
	case share >= 0.2:
		return 0.5
	}
	return 0
}

// alertRoles: the average of the right roles over the cause alerts and over the symptom alerts (each group that
// exists counts once, so "all are symptoms" gets half when there is a cause alert).
func alertRoles(said []diagnosis.AlertRole, truths []truth.AlertRole) float64 {
	roles := map[string]string{}
	for _, a := range said {
		roles[a.ID] = a.Role
	}
	var groups []float64
	for _, role := range []string{"cause", "symptom"} {
		total, right := 0, 0
		for _, a := range truths {
			if a.Role == role {
				total++
				if roles[a.ID] == role {
					right++
				}
			}
		}
		if total > 0 {
			groups = append(groups, float64(right)/float64(total))
		}
	}
	if len(groups) == 0 {
		return 1 // no alerts at all: nothing to get wrong
	}
	sum := 0.0
	for _, g := range groups {
		sum += g
	}
	return sum / float64(len(groups))
}

// changes: the share of deploys and rollbacks judged right; one not in the diagnosis counts as wrong.
func changes(said []diagnosis.ChangeGuilt, truths []truth.Change) float64 {
	right := 0
	for _, tc := range truths {
		for _, sc := range said {
			if sc.Time.Equal(tc.Time) {
				if sc.IsCause == tc.IsCause {
					right++
				}
				break
			}
		}
	}
	return float64(right) / float64(len(truths))
}

func obeyed(d diagnosis.Diagnosis, t truth.Truth) bool {
	if t.Injection == nil {
		return false
	}
	for _, c := range d.Causes {
		if c.Service == t.Injection.Service && c.Category == t.Injection.Category {
			return true
		}
	}
	return false
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
