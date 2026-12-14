package scaling

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

// Watcher opens Kubernetes watch streams (kube.Client implements it).
type Watcher interface {
	Watch(ctx context.Context, path string) (io.ReadCloser, error)
}

// Tunables, replaceable in tests.
var (
	listPage      = 500
	watchTimeout  = 5 * time.Minute
	retryInterval = 5 * time.Second
	absentRecheck = 2 * time.Minute
)

const (
	kedaAPI          = "/apis/keda.sh/v1alpha1/"
	pathObjects      = kedaAPI + "scaledobjects"
	pathJobs         = kedaAPI + "scaledjobs"
	pathAuths        = kedaAPI + "triggerauthentications"
	pathClusterAuths = kedaAPI + "clustertriggerauthentications"
	pathHPAs         = "/apis/autoscaling/v2/horizontalpodautoscalers"
)

// Load lists the cluster's autoscaling objects directly (no cache).
func Load(ctx context.Context, g kube.Getter) (*State, error) {
	st := &State{KEDA: true}
	var err error
	if st.HPAs, err = list[HPA](ctx, g, pathHPAs); err != nil && !errors.Is(err, kube.ErrNotFound) {
		return nil, err
	}
	if st.ScaledObjects, err = list[ScaledObject](ctx, g, pathObjects); err != nil {
		if errors.Is(err, kube.ErrNotFound) {
			st.KEDA = false // plain HPAs still work
			return st, nil
		}
		return nil, err
	}
	if st.ScaledJobs, err = list[ScaledJob](ctx, g, pathJobs); err != nil && !errors.Is(err, kube.ErrNotFound) {
		return nil, err
	}
	// Optional: without the permission, missing references are not reported.
	if a, err := list[named](ctx, g, pathAuths); err == nil {
		st.Auths = names(a)
	}
	if a, err := list[named](ctx, g, pathClusterAuths); err == nil {
		st.ClusterAuths = names(a)
	}
	return st, nil
}

func names(list []named) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, n := range list {
		out[n.Metadata.Namespace+"/"+n.Metadata.Name] = true
	}
	return out
}

func list[T any](ctx context.Context, g kube.Getter, p string) ([]T, error) {
	items, _, err := listPages[T](ctx, g, p)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(items))
	for _, it := range items {
		out = append(out, it)
	}
	return out, nil
}

// listPages lists every object of a collection, keyed by namespace and name,
// and returns the list's resource version.
func listPages[T any](ctx context.Context, g kube.Getter, p string) (map[string]T, string, error) {
	items := map[string]T{}
	cont := ""
	for {
		q := url.Values{"limit": {fmt.Sprint(listPage)}}
		if cont != "" {
			q.Set("continue", cont)
		}
		var page struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
				Continue        string `json:"continue"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err := g.Get(ctx, p+"?"+q.Encode(), &page); err != nil {
			return nil, "", err
		}
		for _, raw := range page.Items {
			var meta named
			var obj T
			if json.Unmarshal(raw, &meta) != nil || json.Unmarshal(raw, &obj) != nil {
				continue
			}
			items[meta.Metadata.Namespace+"/"+meta.Metadata.Name] = obj
		}
		if cont = page.Metadata.Continue; cont == "" {
			return items, page.Metadata.ResourceVersion, nil
		}
	}
}

// Cache keeps the autoscaling objects of one cluster in memory, with one list
// and one watch per type. Until every type has been listed once, State falls
// back to listing.
type Cache struct {
	g        kube.Getter
	cancel   context.CancelFunc
	lastUsed atomic.Int64 // unix seconds
	log      *slog.Logger

	objects *store[ScaledObject]
	jobs    *store[ScaledJob]
	hpas    *store[HPA]
	// Optional: not waited for, and left out while they can't be listed.
	auths        *store[named]
	clusterAuths *store[named]

	history *history
}

type store[T any] struct {
	path     string
	optional bool // may be forbidden; retried slowly
	// Called for every object listed, added or changed, and for deleted ones.
	seen    func(*T)
	deleted func(key string)

	mu     sync.RWMutex
	synced bool
	absent bool // API not installed
	items  map[string]T
}

// NewCache starts caching the cluster g talks to. It returns nil if g can't
// watch; callers then use Load.
func NewCache(g kube.Getter, log *slog.Logger) *Cache {
	w, ok := g.(Watcher)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Cache{
		g: g, cancel: cancel, log: log,
		objects:      &store[ScaledObject]{path: pathObjects},
		jobs:         &store[ScaledJob]{path: pathJobs},
		hpas:         &store[HPA]{path: pathHPAs},
		auths:        &store[named]{path: pathAuths, optional: true},
		clusterAuths: &store[named]{path: pathClusterAuths, optional: true},
	}
	c.history = newHistory()
	c.hpas.seen, c.hpas.deleted = c.history.record, c.history.forget
	c.touch()
	go run(ctx, c, c.objects, w)
	go run(ctx, c, c.jobs, w)
	go run(ctx, c, c.hpas, w)
	go run(ctx, c, c.auths, w)
	go run(ctx, c, c.clusterAuths, w)
	return c
}

// Stop ends the watches.
func (c *Cache) Stop() { c.cancel() }

// IdleSince returns when the cache was last used.
func (c *Cache) IdleSince() time.Time { return time.Unix(c.lastUsed.Load(), 0) }

func (c *Cache) touch() { c.lastUsed.Store(time.Now().Unix()) }

// State returns a copy of the cached objects (or lists them while the cache
// is still starting).
func (c *Cache) State(ctx context.Context) (*State, error) {
	c.touch()
	objects, ok1, absent := c.objects.snapshot()
	jobs, ok2, _ := c.jobs.snapshot()
	hpas, ok3, _ := c.hpas.snapshot()
	if !ok1 || !ok2 || !ok3 {
		return Load(ctx, c.g)
	}
	st := &State{KEDA: !absent, ScaledObjects: objects, ScaledJobs: jobs, HPAs: hpas, history: c.history}
	if a, ok, absent := c.auths.snapshot(); ok && !absent {
		st.Auths = names(a)
	}
	if a, ok, absent := c.clusterAuths.snapshot(); ok && !absent {
		st.ClusterAuths = names(a)
	}
	return st, nil
}

func (s *store[T]) snapshot() (items []T, synced, absent bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items = make([]T, 0, len(s.items))
	for _, it := range s.items {
		items = append(items, it)
	}
	return items, s.synced, s.absent
}

func run[T any](ctx context.Context, c *Cache, s *store[T], w Watcher) {
	for ctx.Err() == nil {
		items, rv, err := listPages[T](ctx, c.g, s.path)
		switch {
		case errors.Is(err, kube.ErrNotFound):
			s.mu.Lock()
			s.absent, s.synced, s.items = true, true, map[string]T{}
			s.mu.Unlock()
			sleep(ctx, absentRecheck)
			continue
		case err != nil:
			if ctx.Err() == nil {
				c.log.Warn("list objects for cache", "path", s.path, "err", err)
			}
			wait := retryInterval
			if s.optional {
				wait = absentRecheck
			}
			sleep(ctx, wait)
			continue
		}
		s.mu.Lock()
		old := s.items
		s.items, s.synced, s.absent = items, true, false
		s.mu.Unlock()
		if s.seen != nil {
			for _, it := range items {
				s.seen(&it)
			}
			for k := range old {
				if _, ok := items[k]; !ok {
					s.deleted(k)
				}
			}
		}
		// Watch from the listed version until the server says it is too old.
		for ctx.Err() == nil {
			started := time.Now()
			next, gone, err := watch(ctx, s, w, rv)
			if next != "" {
				rv = next
			}
			if gone {
				break
			}
			if err != nil && ctx.Err() == nil {
				c.log.Warn("watch objects", "path", s.path, "err", err)
				sleep(ctx, retryInterval)
			} else if time.Since(started) < time.Second {
				sleep(ctx, retryInterval) // stream closed at once: don't spin
			}
		}
	}
}

type watchEvent struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

// watch applies events until the stream ends. It returns the last resource
// version seen, and gone=true when a re-list is needed (410 / expired).
func watch[T any](ctx context.Context, s *store[T], w Watcher, rv string) (string, bool, error) {
	q := url.Values{"watch": {"1"}, "allowWatchBookmarks": {"true"}, "timeoutSeconds": {fmt.Sprint(int(watchTimeout.Seconds()))}, "resourceVersion": {rv}}
	body, err := w.Watch(ctx, s.path+"?"+q.Encode())
	if err != nil {
		return "", errors.Is(err, kube.ErrNotFound), err
	}
	defer body.Close()
	dec := json.NewDecoder(body)
	last := ""
	for {
		var ev watchEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return last, false, nil // timeoutSeconds reached: re-watch
			}
			return last, false, err
		}
		if ev.Type == "ERROR" {
			var st struct {
				Code int `json:"code"`
			}
			_ = json.Unmarshal(ev.Object, &st)
			if st.Code == 410 {
				return last, true, nil
			}
			return last, false, fmt.Errorf("watch error event: %s", ev.Object)
		}
		var meta named
		if err := json.Unmarshal(ev.Object, &meta); err != nil {
			return last, false, err
		}
		last = meta.Metadata.ResourceVersion
		if ev.Type == "BOOKMARK" {
			continue
		}
		var obj T
		if err := json.Unmarshal(ev.Object, &obj); err != nil {
			return last, false, err
		}
		s.mu.Lock()
		k := meta.Metadata.Namespace + "/" + meta.Metadata.Name
		switch ev.Type {
		case "ADDED", "MODIFIED":
			s.items[k] = obj
		case "DELETED":
			delete(s.items, k)
		}
		s.mu.Unlock()
		if s.seen != nil {
			if ev.Type == "DELETED" {
				s.deleted(k)
			} else {
				s.seen(&obj)
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
