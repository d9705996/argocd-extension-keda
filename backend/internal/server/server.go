// Package server exposes the HTTP API that Argo CD's proxy extension forwards
// /extensions/keda/* requests to.
//
// Trust model: Argo CD authenticates the user and checks that they may `get`
// the application and `invoke` the extension before forwarding, then sets the
// Argocd-* headers. The backend therefore must only be reachable from
// argocd-server (see the NetworkPolicy in deploy/).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/argocd"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/clusters"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/scaling"
)

const (
	headerApp     = "Argocd-Application-Name"
	InClusterURL  = "https://kubernetes.default.svc"
	InClusterName = "in-cluster"
)

type Server struct {
	// The cluster the backend runs in (Argo CD's cluster): Applications are
	// read here.
	Kube kube.Getter
	// How Argo CD destinations refer to that cluster: by server URL or name.
	ClusterURLs  map[string]bool
	ClusterNames map[string]bool
	// Resolves an application's destination to its cluster. When nil, only the
	// local cluster is served.
	Clusters *clusters.Registry
	// Argo CD's namespace, where argocd-cm is.
	ArgoCDNamespace string
	// Keep each cluster's autoscaling objects in memory (list + watch).
	Cache bool
	Log   *slog.Logger

	once    sync.Once
	live    scaling.Live
	config  scaling.Live // argocd-cm, kept longer
	cacheMu sync.Mutex
	caches  map[string]*clusterCache
}

type clusterCache struct {
	getter kube.Getter // the client the cache was built with
	cache  *scaling.Cache
}

const (
	cacheIdle = 30 * time.Minute // stop watching a remote cluster nobody looks at
	localKey  = "local"
)

type errorBody struct {
	Error string `json:"error"`
}

func (s *Server) Handler() http.Handler {
	s.once.Do(func() {
		if s.Clusters == nil {
			s.Clusters = &clusters.Registry{Local: s.Kube, LocalURLs: s.ClusterURLs, LocalNames: s.ClusterNames, LocalName: s.LocalClusterName()}
		}
		if s.ArgoCDNamespace == "" {
			s.ArgoCDNamespace = "argocd"
		}
		s.config.TTL = time.Minute
		if s.Cache {
			// Argo CD's own cluster is watched from the start, for the history.
			s.cache(&clusters.Target{Name: s.LocalClusterName(), Local: true, Kube: s.Kube})
			go s.stopIdleCaches()
		}
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/v1/status", s.status)
	return mux
}

// StatusResponse is the autoscaling of one application, or of one of its
// resources.
type StatusResponse struct {
	Application string           `json:"application"`
	Cluster     string           `json:"cluster"`
	KEDA        bool             `json:"keda"` // installed on that cluster
	Status      scaling.Status   `json:"status"`
	Scalers     []scaling.Scaler `json:"scalers"`
}

// status returns the autoscalers of the application in the request header.
// With group/kind/namespace/name parameters, only those that are, or scale,
// that resource. "replicas" parameters (<group>/<kind>/<namespace>/<name>=<n>,
// or no number) pass on what Argo CD's desired manifests say, for workloads
// whose live object doesn't tell.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	git, err := parseReplicas(q["replicas"])
	if err != nil {
		s.fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ref := scaling.Ref{Group: q.Get("group"), Kind: q.Get("kind"), Namespace: q.Get("namespace"), Name: q.Get("name")}
	if (ref.Kind == "") != (ref.Name == "") {
		s.fail(w, http.StatusBadRequest, "kind and name are required")
		return
	}
	app, target, ok := s.appTarget(w, r)
	if !ok {
		return
	}
	st, err := s.state(ctx, target)
	if err != nil {
		s.Log.Error("read autoscalers", "cluster", target.Name, "err", err)
		s.clusterFail(w, target, "could not read autoscaling objects from cluster "+target.Name, err)
		return
	}
	list := scaling.Scalers(ctx, st, s.live.For(clusterKey(target), target.Kube), scaling.Options{
		App: app, Git: git, GloballyIgnored: s.globallyIgnored(ctx),
	})
	if ref.Kind != "" {
		// The list only holds what belongs to the application, so filtering it
		// can't reveal anything else.
		list = only(list, ref)
	}
	writeJSON(w, http.StatusOK, StatusResponse{
		Application: app.Metadata.Namespace + "/" + app.Metadata.Name, Cluster: target.Name,
		KEDA: st.KEDA, Status: scaling.Worst(list), Scalers: list,
	})
}

func only(list []scaling.Scaler, ref scaling.Ref) []scaling.Scaler {
	out := []scaling.Scaler{}
	for _, x := range list {
		hpa := ref.Kind == "HorizontalPodAutoscaler" && x.HPA == ref.Name && x.Ref.Namespace == ref.Namespace
		if x.Ref == ref || hpa || (x.Target != nil && *x.Target == ref) {
			out = append(out, x)
		}
	}
	return out
}

func parseReplicas(params []string) (map[string]*int32, error) {
	out := map[string]*int32{}
	for _, p := range params {
		key, v, ok := strings.Cut(p, "=")
		if !ok || strings.Count(key, "/") != 3 {
			return nil, errors.New("replicas must be <group>/<kind>/<namespace>/<name>=<n>")
		}
		if v == "" {
			out[key] = nil
			continue
		}
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return nil, errors.New("replicas must be a number")
		}
		n32 := int32(n)
		out[key] = &n32
	}
	return out, nil
}

// globallyIgnored looks for spec.replicas in Argo CD's system-wide
// ignoreDifferences (argocd-cm). Best effort: the values are YAML, searched
// as text.
func (s *Server) globallyIgnored(ctx context.Context) func(scaling.Ref) bool {
	cm, err := s.config.For(localKey, s.Kube).ConfigMap(ctx, s.ArgoCDNamespace, "argocd-cm")
	if err != nil {
		return nil
	}
	const prefix = "resource.customizations.ignoreDifferences."
	return func(r scaling.Ref) bool {
		kind := r.Kind
		if r.Group != "" {
			kind = r.Group + "_" + r.Kind
		}
		for _, v := range []string{cm[prefix+"all"], cm[prefix+kind]} {
			if strings.Contains(v, "/spec/replicas") || strings.Contains(v, ".spec.replicas") || strings.Contains(v, "kube-controller-manager") {
				return true
			}
		}
		return false
	}
}

// state reads a cluster's autoscaling objects, from its cache when enabled.
func (s *Server) state(ctx context.Context, t *clusters.Target) (*scaling.State, error) {
	if c := s.cache(t); c != nil {
		return c.State(ctx)
	}
	return scaling.Load(ctx, t.Kube)
}

func (s *Server) cache(t *clusters.Target) *scaling.Cache {
	if !s.Cache {
		return nil
	}
	key := clusterKey(t)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.caches == nil {
		s.caches = map[string]*clusterCache{}
	}
	if cc, ok := s.caches[key]; ok {
		if cc.getter == t.Kube {
			return cc.cache
		}
		// The cluster's credentials changed: rebuild with the new client.
		if cc.cache != nil {
			cc.cache.Stop()
		}
	}
	c := scaling.NewCache(t.Kube, s.Log)
	s.caches[key] = &clusterCache{getter: t.Kube, cache: c}
	if c != nil {
		s.Log.Info("cache started", "cluster", t.Name)
	}
	return c
}

func (s *Server) stopIdleCaches() {
	for range time.Tick(5 * time.Minute) {
		s.cacheMu.Lock()
		for k, cc := range s.caches {
			if k != localKey && cc.cache != nil && time.Since(cc.cache.IdleSince()) > cacheIdle {
				cc.cache.Stop()
				delete(s.caches, k)
				s.Log.Info("cache stopped (idle)", "cluster", k)
			}
		}
		s.cacheMu.Unlock()
	}
}

// clusterKey identifies a cluster for the caches: the local one is reached
// by URL or by name, both are the same cluster.
func clusterKey(t *clusters.Target) string {
	if t.Local {
		return localKey
	}
	return t.Name + "|" + t.Server
}

// appTarget reads the application named in the request header and resolves
// the cluster it is deployed to. On failure it writes the error response.
func (s *Server) appTarget(w http.ResponseWriter, r *http.Request) (*argocd.Application, *clusters.Target, bool) {
	appNS, appName, err := argocd.ParseAppHeader(r.Header.Get(headerApp))
	if err != nil {
		s.fail(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	app, err := argocd.Get(r.Context(), s.Kube, appNS, appName)
	if err != nil {
		if errors.Is(err, kube.ErrNotFound) {
			s.fail(w, http.StatusNotFound, "application not found")
			return nil, nil, false
		}
		s.Log.Error("get application", "app", appNS+"/"+appName, "err", err)
		s.fail(w, http.StatusBadGateway, "could not read application")
		return nil, nil, false
	}
	// The Application's own destination decides the cluster, never a header.
	d := app.Spec.Destination
	target, err := s.Clusters.Resolve(r.Context(), d.Server, d.Name)
	if err != nil {
		switch {
		case errors.Is(err, clusters.ErrRemoteDisabled), errors.Is(err, clusters.ErrUnknownCluster), errors.Is(err, kube.ErrUnsupportedAuth):
			s.fail(w, http.StatusNotImplemented, err.Error())
		default:
			s.Log.Error("resolve cluster", "app", appNS+"/"+appName, "err", err)
			s.fail(w, http.StatusBadGateway, "could not connect to the application's cluster")
		}
		return nil, nil, false
	}
	return app, target, true
}

// LocalClusterName is how Argo CD names the cluster the backend runs in.
func (s *Server) LocalClusterName() string {
	if s.ClusterNames[InClusterName] || len(s.ClusterNames) == 0 {
		return InClusterName
	}
	names := make([]string, 0, len(s.ClusterNames))
	for n := range s.ClusterNames {
		names = append(names, n)
	}
	sort.Strings(names)
	return names[0]
}

// clusterFail reports a failed cluster read. Credential plugin problems are
// configuration the user can act on (501 with the reason); anything else is
// a 502 without internal details.
func (s *Server) clusterFail(w http.ResponseWriter, t *clusters.Target, msg string, err error) {
	if errors.Is(err, kube.ErrUnsupportedAuth) {
		s.fail(w, http.StatusNotImplemented, "cluster "+t.Name+": "+err.Error())
		return
	}
	s.fail(w, http.StatusBadGateway, msg)
}

func (s *Server) fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorBody{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ParseList turns a comma separated list into a set.
func ParseList(v string) map[string]bool {
	set := map[string]bool{}
	for _, u := range strings.Split(v, ",") {
		if u = strings.TrimSpace(u); u != "" {
			set[u] = true
		}
	}
	return set
}
