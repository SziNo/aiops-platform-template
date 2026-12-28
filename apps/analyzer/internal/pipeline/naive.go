// Package pipeline turns an incident snapshot into a diagnosis.
//
// Naive is the yardstick: a diagnosis without any thought. Rules is the analyzer's first real method, steps 1-3 of
// docs/aiops/design.md, with no model. Both know no application: every name comes from the snapshot.
package pipeline

import (
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/diagnosis"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// Naive gives a diagnosis without any thought: the cause is in the service of the very first alert; the last deploy is guilty if there was one, and a
// rollback helps, otherwise a restart. An analyzer that is not clearly better than this is worth nothing.
func Naive(inc *model.Incident) diagnosis.Diagnosis {
	d := diagnosis.Diagnosis{Format: diagnosis.Format, Incident: inc.ID, Verdict: "no_incident", Confidence: 0.5}
	var deploys []model.Change
	for _, c := range inc.Changes {
		if c.IsDeploy() {
			deploys = append(deploys, c)
		}
	}
	first := firstAlert(inc.Alerts)
	if first != nil {
		d.Verdict = "incident"
		category, action := "unknown", "restart"
		if len(deploys) > 0 {
			category, action = "bad_configuration", "rollback"
		}
		d.Causes = []diagnosis.Cause{{
			Service: first.Service, Category: category, From: first.FiredAt, To: first.ResolvedAt,
			Action: action, Confidence: 0.5,
		}}
	}
	for _, a := range inc.Alerts {
		role := "symptom"
		if first != nil && a.ID == first.ID {
			role = "cause"
		}
		d.Alerts = append(d.Alerts, diagnosis.AlertRole{ID: a.ID, Role: role})
	}
	for i, c := range deploys {
		d.Changes = append(d.Changes, diagnosis.ChangeGuilt{Time: c.Time, IsCause: i == len(deploys)-1})
	}
	return d
}

func firstAlert(alerts []model.Alert) *model.Alert {
	var first *model.Alert
	for i := range alerts {
		if first == nil || alerts[i].FiredAt.Before(first.FiredAt) {
			first = &alerts[i]
		}
	}
	return first
}
