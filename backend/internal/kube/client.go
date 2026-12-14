// Package kube is a deliberately tiny Kubernetes REST client: the backend only
// GETs and watches a handful of objects, so we avoid pulling in client-go.
package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const saDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// Getter is the subset of Client most packages need (lets tests fake the API).
type Getter interface {
	Get(ctx context.Context, path string, out any) error
}

// ErrNotFound is returned for HTTP 404 responses (missing object or missing API group).
var ErrNotFound = errors.New("not found")

// ErrUnsupportedAuth is returned for cluster credentials this client can't use
// (exec plugins, AWS / GCP / Azure auth providers).
var ErrUnsupportedAuth = errors.New("unsupported cluster authentication")

type Client struct {
	baseURL   string
	http      *http.Client // requests, with a timeout
	stream    *http.Client // watches: no overall timeout, same transport
	tokenPath string       // in-cluster service account token, re-read on each call
	token     string       // static bearer token (remote clusters)
	user      string       // basic auth (remote clusters)
	password  string
	exec      *execTokens // credential plugin / AWS IAM (remote clusters)
}

// RemoteConfig is the "config" field of an Argo CD cluster secret
// (https://argo-cd.readthedocs.io/en/stable/operator-manual/declarative-setup/#clusters).
// []byte fields are base64 in the JSON, as Argo CD writes them.
type RemoteConfig struct {
	BearerToken     string `json:"bearerToken"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	ProxyURL        string `json:"proxyUrl"`
	TLSClientConfig struct {
		Insecure   bool   `json:"insecure"`
		ServerName string `json:"serverName"`
		CAData     []byte `json:"caData"`
		CertData   []byte `json:"certData"`
		KeyData    []byte `json:"keyData"`
	} `json:"tlsClientConfig"`
	ExecProviderConfig *ExecConfig    `json:"execProviderConfig"`
	AWSAuthConfig      *AWSAuthConfig `json:"awsAuthConfig"`
}

// NewRemote builds a client for another cluster from Argo CD's stored
// credentials: bearer token, basic auth, TLS client certificate, or a token
// from a credential plugin (execProviderConfig, awsAuthConfig).
func NewRemote(server string, cfg RemoteConfig) (*Client, error) {
	var tokens *execTokens
	var err error
	switch {
	case cfg.ExecProviderConfig != nil:
		tokens, err = newExecTokens(*cfg.ExecProviderConfig)
	case cfg.AWSAuthConfig != nil:
		if cfg.AWSAuthConfig.ClusterName == "" {
			return nil, fmt.Errorf("%w: awsAuthConfig has no clusterName", ErrUnsupportedAuth)
		}
		tokens, err = newExecTokens(awsExec(*cfg.AWSAuthConfig))
	}
	if err != nil {
		return nil, err
	}
	tc := cfg.TLSClientConfig
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: tc.ServerName, InsecureSkipVerify: tc.Insecure} //nolint:gosec // only when the cluster secret asks for it, as Argo CD does
	if len(tc.CAData) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(tc.CAData) {
			return nil, errors.New("invalid caData in cluster secret")
		}
		tlsConf.RootCAs = pool
	}
	if len(tc.CertData) > 0 || len(tc.KeyData) > 0 {
		cert, err := tls.X509KeyPair(tc.CertData, tc.KeyData)
		if err != nil {
			return nil, fmt.Errorf("invalid client certificate in cluster secret: %w", err)
		}
		tlsConf.Certificates = []tls.Certificate{cert}
	}
	tr := &http.Transport{TLSClientConfig: tlsConf, Proxy: http.ProxyFromEnvironment}
	if cfg.ProxyURL != "" {
		u, err := url.Parse(cfg.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("invalid proxyUrl in cluster secret: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &Client{
		baseURL:  strings.TrimRight(server, "/"),
		http:     &http.Client{Timeout: 15 * time.Second, Transport: tr},
		stream:   &http.Client{Transport: tr},
		token:    cfg.BearerToken,
		user:     cfg.Username,
		password: cfg.Password,
		exec:     tokens,
	}, nil
}

// New builds a client. If KUBE_API_URL is set (e.g. http://127.0.0.1:8001 from
// `kubectl proxy`) it is used without auth; otherwise in-cluster config is used.
func New() (*Client, error) {
	if u := os.Getenv("KUBE_API_URL"); u != "" {
		return &Client{baseURL: strings.TrimRight(u, "/"), http: &http.Client{Timeout: 15 * time.Second}, stream: &http.Client{}}, nil
	}
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("not running in a cluster and KUBE_API_URL is not set")
	}
	caPEM, err := os.ReadFile(saDir + "/ca.crt")
	if err != nil {
		return nil, fmt.Errorf("read CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("invalid service account CA")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	return &Client{
		baseURL:   "https://" + joinHostPort(host, port),
		tokenPath: saDir + "/token",
		http:      &http.Client{Timeout: 15 * time.Second, Transport: tr},
		stream:    &http.Client{Transport: tr},
	}, nil
}

func joinHostPort(host, port string) string {
	if strings.Contains(host, ":") { // IPv6
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}

// authorize sets the request's credentials.
func (c *Client) authorize(req *http.Request) error {
	switch {
	case c.exec != nil:
		tok, err := c.exec.Token(req.Context())
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	case c.tokenPath != "":
		// Re-read on each call: projected service account tokens rotate.
		tok, err := os.ReadFile(c.tokenPath)
		if err != nil {
			return fmt.Errorf("read token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	case c.token != "":
		req.Header.Set("Authorization", "Bearer "+c.token)
	case c.user != "":
		req.SetBasicAuth(c.user, c.password)
	}
	return nil
}

func (c *Client) newRequest(ctx context.Context, path string) (*http.Request, error) {
	return c.newRequestBody(ctx, http.MethodGet, path, nil)
}

func (c *Client) newRequestBody(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, c.authorize(req)
}

// do sends a request; with a credential plugin, a 401 gets one retry with a
// fresh token (the cached one may have been revoked early).
func (c *Client) do(hc *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || c.exec == nil {
		return resp, err
	}
	resp.Body.Close()
	c.exec.Invalidate()
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		if retry.Body, err = req.GetBody(); err != nil {
			return nil, err
		}
	}
	if err := c.authorize(retry); err != nil {
		return nil, err
	}
	return hc.Do(retry)
}

// Watch opens a watch stream (path must include watch=1). The caller reads
// newline separated JSON events and closes the body.
func (c *Client) Watch(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := c.newRequest(ctx, path)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(c.stream, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, ErrNotFound
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("watch %s: %s: %s", path, resp.Status, strings.TrimSpace(string(body)))
	}
	return resp.Body, nil
}

// Get performs GET on an API path and decodes the JSON body into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	req, err := c.newRequest(ctx, path)
	if err != nil {
		return err
	}
	resp, err := c.do(c.http, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
