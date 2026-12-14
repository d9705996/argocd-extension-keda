// Package argocd reads the Application an extension request is made for.
package argocd

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

// ResourceRef identifies a Kubernetes object the way Argo CD does.
type ResourceRef struct {
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

func (r ResourceRef) Key() string {
	return r.Group + "/" + r.Kind + "/" + r.Namespace + "/" + r.Name
}

// IgnoreDifference is an entry of spec.ignoreDifferences.
type IgnoreDifference struct {
	Group                 string   `json:"group"`
	Kind                  string   `json:"kind"`
	Name                  string   `json:"name"`
	Namespace             string   `json:"namespace"`
	JSONPointers          []string `json:"jsonPointers"`
	JQPathExpressions     []string `json:"jqPathExpressions"`
	ManagedFieldsManagers []string `json:"managedFieldsManagers"`
}

type Application struct {
	Metadata struct {
		Name              string     `json:"name"`
		Namespace         string     `json:"namespace"`
		CreationTimestamp *time.Time `json:"creationTimestamp,omitempty"`
	} `json:"metadata"`
	Spec struct {
		Destination struct {
			Server    string `json:"server"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"destination"`
		SyncPolicy struct {
			Automated *struct {
				Enabled  *bool `json:"enabled"`
				SelfHeal bool  `json:"selfHeal"`
			} `json:"automated"`
			SyncOptions []string `json:"syncOptions"`
		} `json:"syncPolicy"`
		IgnoreDifferences []IgnoreDifference `json:"ignoreDifferences"`
	} `json:"spec"`
	Status struct {
		Resources []struct {
			Group     string `json:"group"`
			Kind      string `json:"kind"`
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"resources"`
	} `json:"status"`
}

// ParseAppHeader parses the Argocd-Application-Name header ("<namespace>:<name>").
func ParseAppHeader(v string) (namespace, name string, err error) {
	ns, n, ok := strings.Cut(v, ":")
	if !ok || ns == "" || n == "" {
		return "", "", fmt.Errorf("invalid Argocd-Application-Name header %q, want <namespace>:<name>", v)
	}
	return ns, n, nil
}

func Get(ctx context.Context, g kube.Getter, namespace, name string) (*Application, error) {
	var app Application
	p := "/apis/argoproj.io/v1alpha1/namespaces/" + url.PathEscape(namespace) + "/applications/" + url.PathEscape(name)
	if err := g.Get(ctx, p, &app); err != nil {
		return nil, err
	}
	return &app, nil
}

// Managed returns the resources Argo CD manages for the app.
func (a *Application) Managed() []ResourceRef {
	out := make([]ResourceRef, 0, len(a.Status.Resources))
	for _, r := range a.Status.Resources {
		out = append(out, ResourceRef{Group: r.Group, Kind: r.Kind, Namespace: r.Namespace, Name: r.Name})
	}
	return out
}

// Namespaces returns the namespaces the app deploys into (sorted, unique).
func (a *Application) Namespaces() []string {
	set := map[string]bool{}
	if a.Spec.Destination.Namespace != "" {
		set[a.Spec.Destination.Namespace] = true
	}
	for _, r := range a.Status.Resources {
		if r.Namespace != "" {
			set[r.Namespace] = true
		}
	}
	out := make([]string, 0, len(set))
	for ns := range set {
		out = append(out, ns)
	}
	sort.Strings(out)
	return out
}

// SelfHeal reports whether Argo CD reverts changes made in the cluster.
func (a *Application) SelfHeal() bool {
	p := a.Spec.SyncPolicy.Automated
	return p != nil && p.SelfHeal && (p.Enabled == nil || *p.Enabled)
}

// RespectsIgnoreDifferences reports whether ignored fields are also left
// alone when syncing (by default they are only left out of the diff).
func (a *Application) RespectsIgnoreDifferences() bool {
	for _, o := range a.Spec.SyncPolicy.SyncOptions {
		if strings.EqualFold(strings.ReplaceAll(o, " ", ""), "RespectIgnoreDifferences=true") {
			return true
		}
	}
	return false
}

// IgnoresReplicas reports whether spec.ignoreDifferences covers
// spec.replicas of the workload.
func (a *Application) IgnoresReplicas(r ResourceRef) bool {
	for _, d := range a.Spec.IgnoreDifferences {
		if !glob(d.Group, r.Group) || !glob(d.Kind, r.Kind) ||
			(d.Name != "" && d.Name != r.Name) || (d.Namespace != "" && d.Namespace != r.Namespace) {
			continue
		}
		for _, p := range d.JSONPointers {
			if p == "/spec/replicas" || p == "/spec" {
				return true
			}
		}
		for _, p := range d.JQPathExpressions {
			if strings.TrimSpace(p) == ".spec.replicas" {
				return true
			}
		}
		for _, m := range d.ManagedFieldsManagers {
			// The HPA controller runs in kube-controller-manager; KEDA itself
			// scales between 0 and 1.
			if m == "kube-controller-manager" {
				return true
			}
		}
	}
	return false
}

func glob(pattern, v string) bool {
	ok, err := path.Match(pattern, v)
	return pattern == v || (err == nil && ok)
}
