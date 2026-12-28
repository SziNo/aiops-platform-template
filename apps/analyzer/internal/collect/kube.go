package collect

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/model"
)

// The in-cluster service account files (every pod gets them unless it opts out).
const (
	serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"
	inClusterAPI      = "https://kubernetes.default.svc"
)

// Kube is a small read-only client of the Kubernetes API: plain HTTP GETs of the few lists the analyzer needs,
// instead of client-go (dozens of modules for six requests). The token is re-read for every request: the kubelet
// rotates it.
type Kube struct {
	API       string // https://kubernetes.default.svc, or http://127.0.0.1:8001 through kubectl proxy
	TokenFile string // "" = no token (kubectl proxy adds the user's own)
	HTTP      *http.Client
}

// InCluster returns a client of the cluster the pod runs in, with its service account (the analyzer's read-only
// ClusterRole). It fails outside a pod.
func InCluster(timeout time.Duration) (*Kube, error) {
	ca, err := os.ReadFile(serviceAccountDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("not in a pod (no service account): %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("the service account's ca.crt holds no certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &Kube{API: inClusterAPI, TokenFile: serviceAccountDir + "/token", HTTP: &http.Client{Timeout: timeout, Transport: transport}}, nil
}

func (k *Kube) get(ctx context.Context, path string, v any) error {
	header := http.Header{}
	if k.TokenFile != "" {
		token, err := os.ReadFile(k.TokenFile)
		if err != nil {
			return err
		}
		header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	}
	return getJSON(ctx, k.HTTP, k.API+path, header, v)
}

// The few fields read from each object.
type objectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	CreationTimestamp time.Time         `json:"creationTimestamp"`
	Annotations       map[string]string `json:"annotations"`
	Labels            map[string]string `json:"labels"`
	OwnerReferences   []struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"ownerReferences"`
}

type podTemplate struct {
	Containers []struct {
		Name  string `json:"name"`
		Image string `json:"image"`
	} `json:"containers"`
}

type deploymentList struct {
	Items []struct {
		Metadata objectMeta `json:"metadata"`
		Status   struct {
			Conditions []struct {
				Type           string    `json:"type"`
				Reason         string    `json:"reason"`
				LastUpdateTime time.Time `json:"lastUpdateTime"`
			} `json:"conditions"`
		} `json:"status"`
	} `json:"items"`
}

type replicaSetList struct {
	Items []struct {
		Metadata objectMeta `json:"metadata"`
		Spec     struct {
			Template struct {
				Spec podTemplate `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	} `json:"items"`
}

type podList struct {
	Items []struct {
		Metadata objectMeta `json:"metadata"`
		Status   struct {
			ContainerStatuses []struct {
				Name      string `json:"name"`
				LastState struct {
					Terminated *struct {
						Reason     string    `json:"reason"`
						ExitCode   int       `json:"exitCode"`
						FinishedAt time.Time `json:"finishedAt"`
					} `json:"terminated"`
				} `json:"lastState"`
			} `json:"containerStatuses"`
		} `json:"status"`
	} `json:"items"`
}

type eventList struct {
	Items []struct {
		Reason         string    `json:"reason"`
		Message        string    `json:"message"`
		Type           string    `json:"type"`
		EventTime      time.Time `json:"eventTime"`
		LastTimestamp  time.Time `json:"lastTimestamp"`
		FirstTimestamp time.Time `json:"firstTimestamp"`
		InvolvedObject struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"involvedObject"`
	} `json:"items"`
}

type applicationList struct {
	Items []struct {
		Spec struct {
			Destination struct {
				Namespace string `json:"namespace"`
			} `json:"destination"`
		} `json:"spec"`
		Status struct {
			History []struct {
				Revision   string    `json:"revision"`
				DeployedAt time.Time `json:"deployedAt"`
			} `json:"history"`
		} `json:"status"`
	} `json:"items"`
}

// Changes reads what ran and changed in the window's namespaces: the services (their Deployments), what ran at the
// start, the deploys and rollbacks (from the ReplicaSets: one per version of a Deployment), new services, the
// Kubernetes events, the OOM kills, and the node events (the platform's). Argo CD's history gives the commits.
func (k *Kube) Changes(ctx context.Context, w Window) ([]string, []model.Change, error) {
	var services []string
	var changes []model.Change
	var errs []error
	for _, ns := range w.Namespaces {
		s, c, err := k.namespace(ctx, ns, w)
		services = append(services, s...)
		changes = append(changes, c...)
		if err != nil {
			errs = append(errs, fmt.Errorf("namespace %s: %w", ns, err))
		}
	}
	// Node events: a node gone NotReady, or out of memory, is the platform's
	var nodes eventList
	if err := k.get(ctx, "/api/v1/events?fieldSelector="+url.QueryEscape("involvedObject.kind=Node"), &nodes); err != nil {
		errs = append(errs, fmt.Errorf("node events: %w", err))
	}
	changes = append(changes, events(nodes, w, "platform")...)
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].Time.Before(changes[j].Time) })
	return services, changes, errors.Join(errs...)
}

func (k *Kube) namespace(ctx context.Context, ns string, w Window) ([]string, []model.Change, error) {
	esc := url.PathEscape(ns)
	var deps deploymentList
	if err := k.get(ctx, "/apis/apps/v1/namespaces/"+esc+"/deployments", &deps); err != nil {
		return nil, nil, err
	}
	var rss replicaSetList
	if err := k.get(ctx, "/apis/apps/v1/namespaces/"+esc+"/replicasets", &rss); err != nil {
		return nil, nil, err
	}
	commits := k.commits(ctx, ns)

	var services []string
	var changes []model.Change
	for _, d := range deps.Items {
		service := d.Metadata.Name
		services = append(services, service)
		if inWindow(d.Metadata.CreationTimestamp, w) {
			changes = append(changes, model.Change{Time: d.Metadata.CreationTimestamp, Kind: "start", Service: service})
		}

		// The Deployment's versions, oldest revision first
		type version struct {
			revision int
			created  time.Time
			image    string // the images of its containers, comma separated
			hash     string // the pod template's hash (a new one for every change of the pod spec)
			first    string // the first container's name
		}
		var versions []version
		for _, rs := range rss.Items {
			if !ownedBy(rs.Metadata, "Deployment", service) {
				continue
			}
			rev, _ := strconv.Atoi(rs.Metadata.Annotations["deployment.kubernetes.io/revision"])
			v := version{revision: rev, created: rs.Metadata.CreationTimestamp, hash: rs.Metadata.Labels["pod-template-hash"]}
			var images []string
			for _, c := range rs.Spec.Template.Spec.Containers {
				images = append(images, c.Image)
				if v.first == "" {
					v.first = c.Name
				}
			}
			v.image = strings.Join(images, ",")
			versions = append(versions, v)
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i].revision < versions[j].revision })

		// When the newest revision became current, for a rollback (an old ReplicaSet reused: its creation time
		// says nothing): the Deployment's Progressing condition was updated then
		progressed := time.Time{}
		for _, c := range d.Status.Conditions {
			if c.Type == "Progressing" {
				progressed = c.LastUpdateTime
			}
		}

		// When each version became the current one. A deploy: its ReplicaSet's creation. A rollback (an older
		// ReplicaSet takes over again, so its creation time says nothing): the Deployment's Progressing condition,
		// known only for the newest revision; an older rollback's time is unknown and it is left out.
		effective := make([]time.Time, len(versions))
		for i, v := range versions {
			switch {
			case i == 0 || v.created.After(versions[i-1].created):
				effective[i] = v.created
			case i == len(versions)-1:
				effective[i] = progressed
			}
		}
		if len(versions) > 0 {
			running := versions[0]
			for i, v := range versions {
				if !effective[i].IsZero() && !effective[i].After(w.From) {
					running = v
				}
			}
			changes = append(changes, model.Change{Time: w.From, Kind: "running", Service: service,
				Version: tagOf(running.image), Container: running.first, Configuration: running.hash})
		}
		for i := 1; i < len(versions); i++ {
			prev, cur, at := versions[i-1], versions[i], effective[i]
			if !inWindow(at, w) {
				continue
			}
			kind := "deploy"
			if !cur.created.After(prev.created) {
				kind = "rollback"
			}
			ch := model.Change{Time: at, Kind: kind, Service: service, Container: cur.first, Commit: commitNear(commits, at)}
			switch {
			case tagOf(prev.image) != tagOf(cur.image):
				ch.Setting, ch.From, ch.To = "version", ptr(tagOf(prev.image)), ptr(tagOf(cur.image))
			case prev.image != cur.image:
				ch.Setting, ch.From, ch.To = "image", ptr(prev.image), ptr(cur.image)
			default:
				ch.Setting, ch.From, ch.To = "configuration", ptr(prev.hash), ptr(cur.hash)
			}
			changes = append(changes, ch)
		}
	}

	var evs eventList
	if err := k.get(ctx, "/api/v1/namespaces/"+esc+"/events", &evs); err != nil {
		return services, changes, err
	}
	changes = append(changes, events(evs, w, "")...)

	// An OOM kill leaves no event in the namespace (the kernel kills the process), only the container's last state
	var pods podList
	if err := k.get(ctx, "/api/v1/namespaces/"+esc+"/pods", &pods); err != nil {
		return services, changes, err
	}
	for _, p := range pods.Items {
		for _, cs := range p.Status.ContainerStatuses {
			t := cs.LastState.Terminated
			if t != nil && t.Reason == "OOMKilled" && inWindow(t.FinishedAt, w) {
				changes = append(changes, model.Change{Time: t.FinishedAt, Kind: "event", Reason: "OOMKilled",
					Object: "Pod/" + p.Metadata.Name, Message: fmt.Sprintf("container %s was killed: out of memory", cs.Name)})
			}
		}
	}
	return services, changes, nil
}

// syncRecord is one entry of Argo CD's history: when it synced, and the commit.
type syncRecord struct {
	at       time.Time
	revision string
}

// commits reads Argo CD's sync history for the namespace (none when Argo CD is not installed: a 404 is no error).
func (k *Kube) commits(ctx context.Context, ns string) []syncRecord {
	var apps applicationList
	if err := k.get(ctx, "/apis/argoproj.io/v1alpha1/applications", &apps); err != nil {
		return nil
	}
	var out []syncRecord
	for _, a := range apps.Items {
		if a.Spec.Destination.Namespace != ns {
			continue
		}
		for _, h := range a.Status.History {
			out = append(out, syncRecord{at: h.DeployedAt, revision: h.Revision})
		}
	}
	return out
}

// commitNear: the Argo CD sync within two minutes of a rollout started it; its commit is the change's.
func commitNear(commits []syncRecord, at time.Time) string {
	best, bestGap := "", 2*time.Minute
	for _, c := range commits {
		gap := c.at.Sub(at)
		if gap < 0 {
			gap = -gap
		}
		if gap <= bestGap {
			best, bestGap = c.revision, gap
		}
	}
	if len(best) > 12 {
		best = best[:12]
	}
	return best
}

func events(list eventList, w Window, service string) []model.Change {
	var out []model.Change
	for _, e := range list.Items {
		at := e.LastTimestamp
		if at.IsZero() {
			at = e.EventTime
		}
		if at.IsZero() {
			at = e.FirstTimestamp
		}
		if !inWindow(at, w) {
			continue
		}
		out = append(out, model.Change{Time: at, Kind: "event", Service: service, Reason: e.Reason,
			Message: truncate(e.Message, 300), Object: e.InvolvedObject.Kind + "/" + e.InvolvedObject.Name})
	}
	return out
}

func ownedBy(m objectMeta, kind, name string) bool {
	return slices.ContainsFunc(m.OwnerReferences, func(o struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}) bool {
		return o.Kind == kind && o.Name == name
	})
}

func inWindow(t time.Time, w Window) bool { return !t.IsZero() && !t.Before(w.From) && !t.After(w.To) }

// tagOf: "ghcr.io/x/cart:1.4.2" -> "1.4.2"; "cart@sha256:abc..." -> "sha256:abc..."; several images: each one's tag.
func tagOf(images string) string {
	var tags []string
	for _, image := range strings.Split(images, ",") {
		if i := strings.Index(image, "@"); i >= 0 {
			tags = append(tags, image[i+1:])
			continue
		}
		slash := strings.LastIndex(image, "/")
		if i := strings.LastIndex(image, ":"); i > slash {
			tags = append(tags, image[i+1:])
			continue
		}
		tags = append(tags, "latest")
	}
	return strings.Join(tags, ",")
}

func ptr(s string) *string { return &s }
