package scaling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/argocd"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

// Live reads what is not worth watching cluster-wide (workloads, events,
// jobs) when a request needs it, and remembers it for a few seconds so that
// many viewers cost no more than one.
type Live struct {
	TTL time.Duration // default 10 s

	mu      sync.Mutex
	entries map[string]liveEntry
}

type liveEntry struct {
	at  time.Time
	val any
	err error
}

const maxLiveEntries = 5000

// Cluster is Live for one cluster.
type Cluster struct {
	live *Live
	key  string
	g    kube.Getter
}

// For returns the reader of the cluster g talks to; key identifies it.
func (l *Live) For(key string, g kube.Getter) *Cluster { return &Cluster{live: l, key: key, g: g} }

func cached[T any](ctx context.Context, c *Cluster, path string) (T, error) {
	l := c.live
	ttl := l.TTL
	if ttl == 0 {
		ttl = 10 * time.Second
	}
	key := c.key + " " + path
	l.mu.Lock()
	e, ok := l.entries[key]
	l.mu.Unlock()
	if ok && time.Since(e.at) < ttl {
		v, _ := e.val.(T)
		return v, e.err
	}
	var v T
	err := c.g.Get(ctx, path, &v)
	if ctx.Err() != nil { // the user left: don't remember the failure
		return v, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = map[string]liveEntry{}
	}
	if len(l.entries) >= maxLiveEntries {
		for k, e := range l.entries {
			if time.Since(e.at) >= ttl {
				delete(l.entries, k)
			}
		}
	}
	l.entries[key] = liveEntry{at: time.Now(), val: v, err: err}
	return v, err
}

// errUnsupported: a kind of scale target the backend has no permission for.
var errUnsupported = errors.New("unsupported scale target")

func (c *Cluster) workload(ctx context.Context, r argocd.ResourceRef) (*workload, error) {
	var api string
	switch r.Group + "/" + r.Kind {
	case "apps/Deployment":
		api = "/apis/apps/v1/namespaces/%s/deployments/%s"
	case "apps/StatefulSet":
		api = "/apis/apps/v1/namespaces/%s/statefulsets/%s"
	case "argoproj.io/Rollout":
		api = "/apis/argoproj.io/v1alpha1/namespaces/%s/rollouts/%s"
	default:
		return nil, errUnsupported
	}
	w, err := cached[workload](ctx, c, fmt.Sprintf(api, url.PathEscape(r.Namespace), url.PathEscape(r.Name)))
	if err != nil {
		return nil, err
	}
	return &w, nil
}

const maxEvents = 20

type eventList struct {
	Items []struct {
		InvolvedObject struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"involvedObject"`
		Metadata      ObjectMeta `json:"metadata"`
		Type          string     `json:"type"`
		Reason        string     `json:"reason"`
		Message       string     `json:"message"`
		Count         int32      `json:"count"`
		LastTimestamp *time.Time `json:"lastTimestamp"`
		EventTime     *time.Time `json:"eventTime"`
	} `json:"items"`
}

// events returns the recent events of one object, newest first. Best effort:
// without the permission there are none.
func (c *Cluster) events(ctx context.Context, namespace, kind, name string) []Event {
	q := url.Values{"fieldSelector": {"involvedObject.kind=" + kind}, "limit": {"1000"}}
	l, err := cached[eventList](ctx, c, "/api/v1/namespaces/"+url.PathEscape(namespace)+"/events?"+q.Encode())
	if err != nil {
		return nil
	}
	var out []Event
	for _, it := range l.Items {
		if it.InvolvedObject.Kind != kind || it.InvolvedObject.Name != name {
			continue
		}
		t := it.LastTimestamp
		for _, alt := range []*time.Time{it.EventTime, it.Metadata.CreationTimestamp} {
			if t == nil {
				t = alt
			}
		}
		out = append(out, Event{Time: t, Type: it.Type, Reason: it.Reason, Message: tidy(it.Message), Count: it.Count})
	}
	sortEvents(out)
	return out
}

func sortEvents(ev []Event) {
	sort.SliceStable(ev, func(i, j int) bool {
		a, b := ev[i].Time, ev[j].Time
		return a != nil && (b == nil || a.After(*b))
	})
}

type jobList struct {
	Items []struct {
		Status struct {
			Active int32 `json:"active"`
		} `json:"status"`
	} `json:"items"`
}

// activeJobs counts the running Jobs of a ScaledJob; -1 when unknown.
func (c *Cluster) activeJobs(ctx context.Context, namespace, name string) int32 {
	q := url.Values{"labelSelector": {"scaledjob.keda.sh/name=" + name}}
	l, err := cached[jobList](ctx, c, "/apis/batch/v1/namespaces/"+url.PathEscape(namespace)+"/jobs?"+q.Encode())
	if err != nil {
		return -1
	}
	var n int32
	for _, j := range l.Items {
		if j.Status.Active > 0 {
			n++
		}
	}
	return n
}

type configMap struct {
	Data map[string]string `json:"data"`
}

// ConfigMap returns the data of a ConfigMap.
func (c *Cluster) ConfigMap(ctx context.Context, namespace, name string) (map[string]string, error) {
	cm, err := cached[configMap](ctx, c, "/api/v1/namespaces/"+url.PathEscape(namespace)+"/configmaps/"+url.PathEscape(name))
	return cm.Data, err
}

var urlCredentials = regexp.MustCompile(`(://)[^/\s@"']+@`)

// stripCredentials removes the user info of URLs in a text.
func stripCredentials(s string) string { return urlCredentials.ReplaceAllString(s, "${1}***@") }

// labelSelector matches the selector the HPA controller prints after a metric's
// name, in Go syntax.
var labelSelector = regexp.MustCompile(`[/(]?&LabelSelector\{.*?MatchExpressions:\[\]LabelSelectorRequirement\{[^}]*\},\}\)?`)

// tidy makes a message of Kubernetes or KEDA fit to show.
func tidy(s string) string { return stripCredentials(labelSelector.ReplaceAllString(s, "")) }

// gitReplicas returns spec.replicas of the manifest Argo CD applied, nil when
// the manifest leaves it out. known is false when the live object doesn't
// tell: with server-side apply, the autoscaler takes over the field's
// ownership as soon as it changes the value.
func gitReplicas(w *workload) (n *int32, known bool) {
	for _, m := range w.Metadata.ManagedFields {
		if m.Manager != argocdSSAManager || m.Operation != "Apply" {
			continue
		}
		var f struct {
			Spec map[string]json.RawMessage `json:"f:spec"`
		}
		if json.Unmarshal(m.FieldsV1, &f) == nil {
			if _, ok := f.Spec["f:replicas"]; ok {
				return w.Spec.Replicas, true
			}
		}
		return nil, false
	}
	if a := w.Metadata.Annotations[annLastApplied]; a != "" {
		var m workload
		if json.Unmarshal([]byte(a), &m) == nil {
			return m.Spec.Replicas, true
		}
	}
	return nil, false
}
