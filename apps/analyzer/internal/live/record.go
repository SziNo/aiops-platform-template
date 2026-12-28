package live

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/snapshot"
)

// liveDiagnosis is the file next to a recorded snapshot: the live diagnosis of it. Snapshot readers ignore it (like
// truth.json, it is not part of the snapshot); the download puts it under answers/, where score looks for it.
const liveDiagnosis = "live-diagnosis.json"

// incidentID is what a live incident id looks like (window()); anything else in a URL is refused, so a request can
// never name a path outside the recordings.
var incidentID = regexp.MustCompile(`^live-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$`)

// record saves the snapshot and its diagnosis, then deletes the oldest recordings beyond KeepSnapshots.
func (l *Live) record(inc *model.Incident, r Result) error {
	if err := os.MkdirAll(l.cfg.RecordDir, 0o750); err != nil {
		return err
	}
	dir := filepath.Join(l.cfg.RecordDir, inc.ID)
	if err := snapshot.Write(dir, inc); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r.Diagnosis, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, liveDiagnosis), append(b, '\n'), 0o600); err != nil {
		return err
	}
	return l.prune()
}

type recording struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

// recordings lists the saved snapshots, newest first.
func (l *Live) recordings() ([]recording, error) {
	entries, err := os.ReadDir(l.cfg.RecordDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []recording
	for _, e := range entries {
		if !e.IsDir() || !incidentID.MatchString(e.Name()) {
			continue
		}
		r := recording{ID: e.Name()}
		if info, err := e.Info(); err == nil {
			r.At = info.ModTime().UTC()
		}
		_ = filepath.WalkDir(filepath.Join(l.cfg.RecordDir, e.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil {
					r.Bytes += info.Size()
				}
			}
			return nil
		})
		out = append(out, r)
	}
	// The id starts with the time (live-20261228T103000Z-...): newest first is the ids in reverse
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

func (l *Live) prune() error {
	all, err := l.recordings()
	if err != nil {
		return err
	}
	keep := max(l.cfg.KeepSnapshots, 1)
	for i := keep; i < len(all); i++ {
		if err := os.RemoveAll(filepath.Join(l.cfg.RecordDir, all[i].ID)); err != nil {
			return err
		}
	}
	return nil
}

// Snapshots serves GET /snapshots: the saved recordings, newest first.
func (l *Live) Snapshots(w http.ResponseWriter, _ *http.Request) {
	all, err := l.recordings()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if all == nil {
		all = []recording{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(all)
}

// Snapshot serves GET /snapshots/{id}: one recording as a .tar.gz laid out for the offline tools:
//
//	snapshot/<id>/incident.json, alerts.json, ...   -> move into <collection>/<set>/, add truth.json, then replay/score
//	answers/<id>.json                               -> the live diagnosis: score -answers answers scores it as it was
func (l *Live) Snapshot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !incidentID.MatchString(id) {
		http.Error(w, "not a live incident id", http.StatusBadRequest)
		return
	}
	dir := filepath.Join(l.cfg.RecordDir, id)
	files, err := os.ReadDir(dir)
	if err != nil {
		http.Error(w, "no such recording", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.tar.gz"`)
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		name := "snapshot/" + id + "/" + f.Name()
		if f.Name() == liveDiagnosis {
			name = "answers/" + id + ".json"
		}
		if err := addFile(tw, filepath.Join(dir, f.Name()), name); err != nil {
			return // the answer has started: nothing better to do than to stop it short
		}
	}
	_ = tw.Close()
	_ = gz.Close()
}

func addFile(tw *tar.Writer, path, name string) error {
	f, err := os.Open(path) // #nosec G304 G703 -- a file of a recording folder, its name checked by incidentID
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: info.Size(), ModTime: info.ModTime()}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
