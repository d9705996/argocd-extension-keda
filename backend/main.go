package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/clusters"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/server"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	kc, err := kube.New()
	if err != nil {
		log.Error("kubernetes client", "err", err)
		os.Exit(1)
	}

	urls := env("ALLOWED_CLUSTER_URLS", server.InClusterURL)
	names := env("ALLOWED_CLUSTER_NAMES", server.InClusterName)
	addr := env("LISTEN_ADDR", ":8080")
	s := &server.Server{
		Kube: kc, ClusterURLs: server.ParseList(urls), ClusterNames: server.ParseList(names),
		Log: log,
	}

	// Remote clusters are off by default. When no ConfigMap namespace is
	// specified, the legacy mode reads Argo CD's cluster Secrets.
	remote := os.Getenv("REMOTE_CLUSTERS") == "true"
	argoNS := env("ARGOCD_NAMESPACE", "argocd")
	clusterConfigNS := os.Getenv("CLUSTER_CONFIGMAP_NAMESPACE")
	s.ArgoCDNamespace = argoNS
	// Credential plugins remote clusters may use (execProviderConfig,
	// awsAuthConfig), by file name.
	if v := os.Getenv("ALLOWED_EXEC_COMMANDS"); v != "" {
		kube.AllowedExecCommands = server.ParseList(v)
	}
	s.Clusters = &clusters.Registry{
		Local: kc, LocalURLs: s.ClusterURLs, LocalNames: s.ClusterNames, LocalName: s.LocalClusterName(),
		Remote: remote, Namespace: argoNS, ConfigMapNamespace: clusterConfigNS,
	}
	// Autoscaling objects in memory (list + watch per cluster); CACHE=false
	// lists on every request instead.
	s.Cache = os.Getenv("CACHE") != "false"
	log.Info("config", "remoteClusters", remote, "argocdNamespace", argoNS, "clusterConfigMapNamespace", clusterConfigNS, "cache", s.Cache)

	srv := &http.Server{
		Addr:              addr,
		Handler:           logRequests(log, s.Handler()),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	log.Info("listening", "addr", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server", "err", err)
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" {
			log.Info("request", "method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
				"app", r.Header.Get("Argocd-Application-Name"), "user", r.Header.Get("Argocd-Username"),
				"duration", time.Since(start).String())
		}
	})
}
