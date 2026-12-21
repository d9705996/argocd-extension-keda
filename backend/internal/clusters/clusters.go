// Package clusters resolves an Argo CD destination to a Kubernetes client: the
// cluster the backend runs in, or a remote cluster through configuration
// stored in ConfigMaps or in Argo CD cluster secrets.
//
// Remote support is off unless enabled (REMOTE_CLUSTERS=true). ConfigMaps
// containing non-secret configuration avoid access to Argo CD's Secrets.
// The legacy Secret mode requires permission to list every Secret in the
// Argo CD namespace, including credentials with broad access.
package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

var (
	// ErrRemoteDisabled: the destination is another cluster and remote support is off.
	ErrRemoteDisabled = errors.New("remote clusters are not enabled in the KEDA extension backend")
	// ErrUnknownCluster: no Argo CD cluster secret matches the destination.
	ErrUnknownCluster = errors.New("cluster is not registered in Argo CD")
)

const secretTypeLabel = "argocd.argoproj.io/secret-type=cluster"
const configMapLabel = "keda.argocd-extension.io/cluster=true"

// Target is the cluster an application is deployed to.
type Target struct {
	Name   string // as Argo CD names it, e.g. "in-cluster", "edge-demo"
	Server string
	Local  bool
	Kube   kube.Getter
}

// Registry resolves destinations. Safe for concurrent use.
type Registry struct {
	Local      kube.Getter     // the cluster the backend runs in
	LocalURLs  map[string]bool // how destinations refer to it by server URL
	LocalNames map[string]bool // ... and by cluster name
	LocalName  string          // display name of the local cluster

	Remote             bool
	Namespace          string // Argo CD's namespace (where its cluster secrets live)
	ConfigMapNamespace string // when set, use ConfigMaps instead of Secrets
	TTL                time.Duration

	// NewClient builds a remote client; tests replace it. Default kube.NewRemote.
	NewClient func(server string, cfg kube.RemoteConfig) (kube.Getter, error)
	// Now is replaceable in tests.
	Now func() time.Time

	mu      sync.Mutex
	fetched time.Time
	secrets []secret
	clients map[string]cached // by source object name
}

type secret struct {
	name, server, clusterName, version string
	config                             []byte
}

type cached struct {
	version string
	client  kube.Getter
	err     error
}

// Resolve returns the cluster for a destination given by server URL or name
// (Argo CD sets exactly one of them).
func (r *Registry) Resolve(ctx context.Context, server, name string) (*Target, error) {
	if (server != "" && r.LocalURLs[server]) || (server == "" && name != "" && r.LocalNames[name]) {
		return &Target{Name: r.LocalName, Server: server, Local: true, Kube: r.Local}, nil
	}
	label := name
	if label == "" {
		label = server
	}
	if !r.Remote {
		return nil, fmt.Errorf("%w (target: %s)", ErrRemoteDisabled, label)
	}
	secrets, err := r.list(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range secrets {
		if (server != "" && s.server == server) || (server == "" && s.clusterName == name) {
			c, err := r.client(s)
			if err != nil {
				return nil, fmt.Errorf("cluster %s: %w", s.clusterName, err)
			}
			return &Target{Name: s.clusterName, Server: s.server, Kube: c}, nil
		}
	}
	return nil, fmt.Errorf("%w (target: %s)", ErrUnknownCluster, label)
}

func (r *Registry) list(ctx context.Context) ([]secret, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.secrets != nil && now.Sub(r.fetched) < r.ttl() {
		return r.secrets, nil
	}
	var out []secret
	var err error
	if r.ConfigMapNamespace != "" {
		out, err = r.configMaps(ctx)
	} else {
		out, err = r.clusterSecrets(ctx)
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	r.secrets, r.fetched = out, now
	return out, nil
}

func (r *Registry) configMaps(ctx context.Context) ([]secret, error) {
	var l struct {
		Items []struct {
			Metadata struct {
				Name            string `json:"name"`
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	path := "/api/v1/namespaces/" + url.PathEscape(r.ConfigMapNamespace) + "/configmaps?labelSelector=" + url.QueryEscape(configMapLabel)
	if err := r.Local.Get(ctx, path, &l); err != nil {
		return nil, fmt.Errorf("list cluster ConfigMaps: %w", err)
	}
	out := make([]secret, 0, len(l.Items))
	for _, it := range l.Items {
		out = append(out, secret{
			name:        it.Metadata.Name,
			version:     it.Metadata.ResourceVersion,
			server:      it.Data["server"],
			clusterName: it.Data["name"],
			config:      []byte(it.Data["config"]),
		})
	}
	return out, nil
}

func (r *Registry) clusterSecrets(ctx context.Context) ([]secret, error) {
	var l struct {
		Items []struct {
			Metadata struct {
				Name            string `json:"name"`
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Data map[string][]byte `json:"data"` // base64 decoded by encoding/json
		} `json:"items"`
	}
	path := "/api/v1/namespaces/" + url.PathEscape(r.Namespace) + "/secrets?labelSelector=" + url.QueryEscape(secretTypeLabel)
	if err := r.Local.Get(ctx, path, &l); err != nil {
		return nil, fmt.Errorf("list Argo CD cluster secrets: %w", err)
	}
	out := make([]secret, 0, len(l.Items))
	for _, it := range l.Items {
		out = append(out, secret{
			name:        it.Metadata.Name,
			version:     it.Metadata.ResourceVersion,
			server:      string(it.Data["server"]),
			clusterName: string(it.Data["name"]),
			config:      it.Data["config"],
		})
	}
	return out, nil
}

// client returns the cached client, rebuilt when the source object changes.
func (r *Registry) client(s secret) (kube.Getter, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[s.name]; ok && c.version == s.version {
		return c.client, c.err
	}
	var cfg kube.RemoteConfig
	var c kube.Getter
	err := json.Unmarshal(s.config, &cfg)
	if len(s.config) == 0 {
		err = errors.New("cluster has no config")
	}
	if err == nil {
		newClient := r.NewClient
		if newClient == nil {
			newClient = func(server string, cfg kube.RemoteConfig) (kube.Getter, error) { return kube.NewRemote(server, cfg) }
		}
		c, err = newClient(s.server, cfg)
	}
	if r.clients == nil {
		r.clients = map[string]cached{}
	}
	r.clients[s.name] = cached{version: s.version, client: c, err: err}
	return c, err
}

func (r *Registry) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Registry) ttl() time.Duration {
	if r.TTL > 0 {
		return r.TTL
	}
	return 30 * time.Second
}
