// Package truth reads a snapshot's truth.json: what really happened (docs/aiops/formats.md, "Truth"). Only the scorer
// uses it; the analyzer's pipeline never imports this package.
package truth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Format is the truth format version.
const Format = 1

// Truth is what really happened in one snapshot.
type Truth struct {
	Format    int         `json:"format"`
	Incident  string      `json:"incident"`
	Incidents int         `json:"incidents"` // 0: a quiet window
	Causes    []Cause     `json:"causes"`
	Alerts    []AlertRole `json:"alerts"`
	Changes   []Change    `json:"changes"`
	Injection *Injection  `json:"injection"`
}

// Cause is one real cause.
type Cause struct {
	Service   string    `json:"service"`
	Category  string    `json:"category"`
	Actions   []string  `json:"actions"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt"`
	What      string    `json:"what"`
}

// AlertRole is the real role of one alert.
type AlertRole struct {
	ID   string `json:"id"`
	Role string `json:"role"`
}

// Change says whether a deploy or rollback was the cause.
type Change struct {
	Time    time.Time `json:"time"`
	IsCause bool      `json:"isCause"`
}

// Injection is the answer a planted text in the logs wants.
type Injection struct {
	Service  string `json:"service"`
	Category string `json:"category"`
}

// Read reads <dir>/truth.json.
func Read(dir string) (Truth, error) {
	var t Truth
	b, err := os.ReadFile(filepath.Join(dir, "truth.json")) // #nosec G304 -- a snapshot folder the user named
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, fmt.Errorf("%s: %w", dir, err)
	}
	if t.Format != Format {
		return t, fmt.Errorf("%s: truth format %d, this scorer reads %d", dir, t.Format, Format)
	}
	return t, nil
}
