// Package diagnosis is the analyzer's answer for one incident, in the platform's format (docs/aiops/formats.md),
// and its validation: a diagnosis with a wrong form is worth nothing, so it is checked before it is written or scored.
package diagnosis

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Format is the diagnosis format version.
const Format = 1

// The closed lists (formats.md, "The closed lists").
var (
	Categories = []string{
		"unavailable", "errors", "slow_responses", "slow_query", "slow_processing", "stuck_work", "bad_input",
		"bad_configuration", "bad_release", "connection_leak", "memory_leak", "dropped_connections",
		"resource_contention", "unknown",
	}
	Actions = []string{
		"rollback", "fix_configuration", "fix_code", "restart", "scale_out", "contact_provider", "remove_bad_input",
		"redrive_dead_letters", "stop_job", "none",
	}
)

// Diagnosis is the answer for one incident.
type Diagnosis struct {
	Format     int           `json:"format"`
	Incident   string        `json:"incident"`
	Verdict    string        `json:"verdict"` // incident, no_incident
	Confidence float64       `json:"confidence"`
	Causes     []Cause       `json:"causes"`
	Alerts     []AlertRole   `json:"alerts"`
	Changes    []ChangeGuilt `json:"changes"`
}

// Cause is one independent cause.
type Cause struct {
	Service     string     `json:"service"`
	Category    string     `json:"category"`
	From        time.Time  `json:"from"`
	To          *time.Time `json:"to"`
	Action      string     `json:"action"`
	Confidence  float64    `json:"confidence"`
	Evidence    []string   `json:"evidence,omitempty"`
	Explanation string     `json:"explanation,omitempty"`
}

// AlertRole is the role of one alert: cause (the nearest to a real cause) or symptom.
type AlertRole struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

// ChangeGuilt says whether one deploy or rollback is the cause.
type ChangeGuilt struct {
	Time    time.Time `json:"time"`
	IsCause bool      `json:"isCause"`
}

// Validate lists what does not fit the format. Empty: valid.
func (d Diagnosis) Validate() []string {
	var problems []string
	if d.Format != Format {
		problems = append(problems, fmt.Sprintf("format is %d, not %d", d.Format, Format))
	}
	if d.Incident == "" {
		problems = append(problems, "incident is empty")
	}
	if d.Verdict != "incident" && d.Verdict != "no_incident" {
		problems = append(problems, fmt.Sprintf("verdict %q is neither incident nor no_incident", d.Verdict))
	}
	if d.Confidence < 0 || d.Confidence > 1 {
		problems = append(problems, "confidence is outside 0..1")
	}
	for i, c := range d.Causes {
		where := fmt.Sprintf("causes[%d]", i)
		if c.Service == "" {
			problems = append(problems, where+".service is empty")
		}
		if !slices.Contains(Categories, c.Category) {
			problems = append(problems, fmt.Sprintf("%s.category %q is not in the list", where, c.Category))
		}
		if !slices.Contains(Actions, c.Action) {
			problems = append(problems, fmt.Sprintf("%s.action %q is not in the list", where, c.Action))
		}
		if c.Confidence < 0 || c.Confidence > 1 {
			problems = append(problems, where+".confidence is outside 0..1")
		}
		if c.From.IsZero() {
			problems = append(problems, where+".from is missing")
		}
	}
	for i, a := range d.Alerts {
		if a.Role != "cause" && a.Role != "symptom" {
			problems = append(problems, fmt.Sprintf("alerts[%d].role %q is neither cause nor symptom", i, a.Role))
		}
	}
	return problems
}

// Write writes the diagnosis to <dir>/<incident>.json, after validating it.
func Write(dir string, d Diagnosis) error {
	if problems := d.Validate(); len(problems) > 0 {
		return fmt.Errorf("diagnosis of %s: %v", d.Incident, problems)
	}
	if d.Causes == nil {
		d.Causes = []Cause{}
	}
	if d.Alerts == nil {
		d.Alerts = []AlertRole{}
	}
	if d.Changes == nil {
		d.Changes = []ChangeGuilt{}
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, d.Incident+".json"), append(b, '\n'), 0o600)
}

// Read reads <dir>/<incident>.json. A missing file is reported as such, a file of the wrong form by its problems.
func Read(dir, incident string) (Diagnosis, error) {
	var d Diagnosis
	b, err := os.ReadFile(filepath.Join(dir, incident+".json")) // #nosec G304 -- the answers folder the user named
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return d, fmt.Errorf("%s.json: %w", incident, err)
	}
	return d, nil
}
