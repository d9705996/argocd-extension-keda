package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

type fakeGetter struct {
	calls int
	get   func(string, any) error
}

func (g *fakeGetter) Get(_ context.Context, path string, out any) error {
	g.calls++
	if g.get != nil {
		return g.get(path, out)
	}
	return nil
}

func TestConfigMapRegistry(t *testing.T) {
	now := time.Now()
	version := "1"
	ca := "Y2Ex"
	local := &fakeGetter{get: func(path string, out any) error {
		want := "/api/v1/namespaces/keda-clusters/configmaps?labelSelector=keda.argocd-extension.io%2Fcluster%3Dtrue"
		if path != want {
			return fmt.Errorf("unexpected API request: %s", path)
		}
		config := fmt.Sprintf(`{"tlsClientConfig":{"caData":%q}}`, ca)
		data, err := json.Marshal(map[string]any{"items": []any{
			map[string]any{
				"metadata": map[string]string{"name": "cluster-a", "resourceVersion": version},
				"data":     map[string]string{"name": "a", "server": "https://a.example", "config": config},
			},
		}})
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	}}
	clients := 0
	r := &Registry{
		Local:              local,
		Remote:             true,
		Namespace:          "argocd",
		ConfigMapNamespace: "keda-clusters",
		Now:                func() time.Time { return now },
		NewClient: func(server string, cfg kube.RemoteConfig) (kube.Getter, error) {
			clients++
			if server != "https://a.example" || string(cfg.TLSClientConfig.CAData) != fmt.Sprintf("ca%d", clients) {
				t.Fatalf("unexpected client config: %s %+v", server, cfg)
			}
			return &fakeGetter{}, nil
		},
	}

	first, err := r.Resolve(context.Background(), "", "a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Resolve(context.Background(), "https://a.example", "")
	if err != nil || first.Kube != second.Kube || local.calls != 1 || clients != 1 {
		t.Fatalf("expected cached client and ConfigMaps: err=%v calls=%d clients=%d", err, local.calls, clients)
	}

	version, ca = "2", "Y2Ey"
	now = now.Add(31 * time.Second)
	updated, err := r.Resolve(context.Background(), "", "a")
	if err != nil || updated.Kube == first.Kube || local.calls != 2 || clients != 2 {
		t.Fatalf("expected refreshed client: err=%v calls=%d clients=%d", err, local.calls, clients)
	}
}

func TestConfigMapRegistryDoesNotFallBackToSecrets(t *testing.T) {
	local := &fakeGetter{get: func(path string, _ any) error {
		if !strings.Contains(path, "/configmaps?") {
			t.Fatalf("unexpected non-ConfigMap request: %s", path)
		}
		return errors.New("forbidden")
	}}
	r := &Registry{Local: local, Remote: true, Namespace: "argocd", ConfigMapNamespace: "keda-clusters"}
	_, err := r.Resolve(context.Background(), "", "a")
	if err == nil || !strings.Contains(err.Error(), "list cluster ConfigMaps") || local.calls != 1 {
		t.Fatalf("expected ConfigMap error without Secret fallback: %v, calls=%d", err, local.calls)
	}
}

func TestConfigMapRegistryRejectsInvalidConfig(t *testing.T) {
	local := &fakeGetter{get: func(_ string, out any) error {
		return json.Unmarshal([]byte(`{"items":[{"metadata":{"name":"cluster-a","resourceVersion":"1"},"data":{"name":"a","server":"https://a.example","config":"not JSON"}}]}`), out)
	}}
	r := &Registry{Local: local, Remote: true, ConfigMapNamespace: "keda-clusters"}
	if _, err := r.Resolve(context.Background(), "", "a"); err == nil {
		t.Fatal("expected invalid cluster config to fail")
	}
}

func TestLegacySecretRegistry(t *testing.T) {
	local := &fakeGetter{get: func(path string, out any) error {
		if !strings.HasPrefix(path, "/api/v1/namespaces/argocd/secrets?") {
			t.Fatalf("unexpected API request: %s", path)
		}
		return json.Unmarshal([]byte(`{"items":[{"metadata":{"name":"cluster-a","resourceVersion":"1"},"data":{"name":"YQ==","server":"aHR0cHM6Ly9hLmV4YW1wbGU=","config":"e30="}}]}`), out)
	}}
	r := &Registry{
		Local: local, Remote: true, Namespace: "argocd",
		NewClient: func(server string, _ kube.RemoteConfig) (kube.Getter, error) {
			if server != "https://a.example" {
				t.Fatalf("unexpected server %q", server)
			}
			return &fakeGetter{}, nil
		},
	}
	target, err := r.Resolve(context.Background(), "", "a")
	if err != nil || target.Name != "a" {
		t.Fatalf("expected legacy Secret discovery: target=%v err=%v", target, err)
	}
}
