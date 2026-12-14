package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/scaling"
)

// fakeKube serves canned JSON by API path (query ignored).
type fakeKube map[string]string

func (f fakeKube) Get(_ context.Context, path string, out any) error {
	path, _, _ = strings.Cut(path, "?")
	body, ok := f[path]
	if !ok {
		return kube.ErrNotFound
	}
	return json.Unmarshal([]byte(body), out)
}

const (
	appPath     = "/apis/argoproj.io/v1alpha1/namespaces/argocd/applications/shop"
	objectsPath = "/apis/keda.sh/v1alpha1/scaledobjects"
	jobsPath    = "/apis/keda.sh/v1alpha1/scaledjobs"
	authsPath   = "/apis/keda.sh/v1alpha1/triggerauthentications"
	hpasPath    = "/apis/autoscaling/v2/horizontalpodautoscalers"
	workerPath  = "/apis/apps/v1/namespaces/shop/deployments/worker"
	eventsPath  = "/api/v1/namespaces/shop/events"
)

func app(policy string) string {
	return `{"metadata": {"name": "shop", "namespace": "argocd"},
	  "spec": {"destination": {"server": "https://kubernetes.default.svc", "namespace": "shop"}` + policy + `},
	  "status": {"resources": [
	    {"group": "apps", "kind": "Deployment", "namespace": "shop", "name": "worker"},
	    {"group": "keda.sh", "kind": "ScaledObject", "namespace": "shop", "name": "worker"},
	    {"group": "keda.sh", "kind": "ScaledJob", "namespace": "shop", "name": "report"}]}}`
}

func object(annotations, spec, status string) string {
	return `{"items": [{"metadata": {"name": "worker", "namespace": "shop", "annotations": {` + annotations + `}},
	  "spec": {"scaleTargetRef": {"name": "worker"}, "minReplicaCount": 1, "maxReplicaCount": 10` + spec + `}, "status": {` + status + `}}]}`
}

func hpa(current, desired, average, limited string) string {
	return `{"items": [{"metadata": {"name": "keda-hpa-worker", "namespace": "shop", "ownerReferences": [{"apiVersion": "keda.sh/v1alpha1", "kind": "ScaledObject", "name": "worker"}]},
	  "spec": {"scaleTargetRef": {"apiVersion": "apps/v1", "kind": "Deployment", "name": "worker"}, "minReplicas": 1, "maxReplicas": 10,
	    "metrics": [{"type": "External", "external": {"metric": {"name": "s0-redis-orders"}, "target": {"type": "AverageValue", "averageValue": "5"}}}]},
	  "status": {"currentReplicas": ` + current + `, "desiredReplicas": ` + desired + `,
	    "currentMetrics": [{"type": "External", "external": {"metric": {"name": "s0-redis-orders"}, "current": {"averageValue": "` + average + `"}}}],
	    "conditions": [{"type": "AbleToScale", "status": "True"}, {"type": "ScalingActive", "status": "True"}` + limited + `]}}]}`
}

func deployment(replicas, lastApplied string) string {
	b, _ := json.Marshal(lastApplied)
	return `{"metadata": {"annotations": {"kubectl.kubernetes.io/last-applied-configuration": ` + string(b) + `}},
	  "spec": {"replicas": ` + replicas + `}, "status": {"replicas": ` + replicas + `, "readyReplicas": ` + replicas + `}}`
}

const (
	redisTrigger = `, "triggers": [{"type": "redis", "name": "orders", "metadata": {"address": "redis://me:pw@redis:6379", "password": "pw", "passwordFromEnv": "REDIS_PW", "listLength": "5"}}]`
	ready        = `"externalMetricNames": ["s0-redis-orders"], "conditions": [{"type": "Ready", "status": "True"}, {"type": "Active", "status": "True"}]`
	empty        = `{"items": []}`
)

// A worker that 17 queued orders keep at 4 pods (4.25 per pod, 5 wanted).
func demo() fakeKube {
	return fakeKube{
		appPath: app(""), objectsPath: object("", redisTrigger, ready), jobsPath: empty, authsPath: empty,
		hpasPath: hpa("4", "4", "4250m", ""), workerPath: deployment("4", `{"spec": {}}`),
	}
}

func handler(k fakeKube) http.Handler {
	s := &Server{Kube: k, ClusterURLs: ParseList(InClusterURL), ClusterNames: ParseList(InClusterName), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return s.Handler()
}

func get(k fakeKube, path, app string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if app != "" {
		req.Header.Set(headerApp, app)
	}
	rec := httptest.NewRecorder()
	handler(k).ServeHTTP(rec, req)
	return rec
}

func status(t *testing.T, k fakeKube, query string) StatusResponse {
	t.Helper()
	rec := get(k, "/api/v1/status"+query, "argocd:shop")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var resp StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func one(t *testing.T, k fakeKube, want scaling.Status) scaling.Scaler {
	t.Helper()
	r := status(t, k, "")
	if len(r.Scalers) != 1 {
		t.Fatalf("%d scalers, want 1", len(r.Scalers))
	}
	if r.Status != want {
		t.Fatalf("status %s (%s), want %s; findings %+v", r.Status, r.Scalers[0].Why, want, r.Scalers[0].Findings)
	}
	return r.Scalers[0]
}

func finding(s scaling.Scaler, code string) *scaling.Finding {
	for i := range s.Findings {
		if s.Findings[i].Code == code {
			return &s.Findings[i]
		}
	}
	return nil
}

func TestHealthy(t *testing.T) {
	s := one(t, demo(), scaling.Healthy)
	if s.HPA != "keda-hpa-worker" || *s.Current != 4 || s.Git.State != "free" || len(s.Findings) != 0 {
		t.Fatalf("got %+v", s)
	}
	tr := s.Triggers[0]
	if tr.Current != "4.25" || tr.Target != "5" || tr.Unit != "per pod" || *tr.Wants != 4 || !tr.Deciding {
		t.Fatalf("trigger %+v", tr)
	}
	if !strings.Contains(s.Why, "orders (redis) asks for about 4") {
		t.Errorf("why: %s", s.Why)
	}
	if tr.Metadata["password"] != "(hidden)" || tr.Metadata["address"] != "redis://***@redis:6379" || tr.Metadata["passwordFromEnv"] != "REDIS_PW" {
		t.Errorf("metadata %v", tr.Metadata)
	}
}

func TestAtMaximum(t *testing.T) {
	k := demo()
	k[hpasPath] = hpa("10", "10", "20", `, {"type": "ScalingLimited", "status": "True", "reason": "TooManyReplicas"}`)
	k[workerPath] = deployment("10", `{"spec": {}}`)
	s := one(t, k, scaling.Maxed)
	if finding(s, "at-max") == nil || !strings.Contains(s.Why, "about 40") {
		t.Fatalf("why %q, findings %+v", s.Why, s.Findings)
	}
}

func TestScaledToZero(t *testing.T) {
	k := demo()
	k[hpasPath] = strings.Replace(hpa("0", "0", "3", ""), `{"type": "ScalingActive", "status": "True"}`, `{"type": "ScalingActive", "status": "False", "reason": "ScalingDisabled"}`, 1)
	k[workerPath] = deployment("0", `{"spec": {}}`)
	if s := one(t, k, scaling.Idle); s.Triggers[0].Wants != nil {
		t.Fatalf("left-over metric used: %+v", s.Triggers[0])
	}
}

func TestFailingTriggerAndFallback(t *testing.T) {
	k := demo()
	k[objectsPath] = object("", redisTrigger, `"externalMetricNames": ["s0-redis-orders"],
	  "health": {"s0-redis-orders": {"numberOfFailures": 7, "status": "Failing"}},
	  "conditions": [{"type": "Ready", "status": "False", "reason": "TriggerError", "message": "generic"}]`)
	k[eventsPath] = `{"items": [
	  {"involvedObject": {"kind": "ScaledObject", "name": "worker"}, "type": "Warning", "reason": "KEDAScalerFailed", "message": "dial redis://a:b@redis: refused", "lastTimestamp": "2026-12-14T10:00:00Z"},
	  {"involvedObject": {"kind": "ScaledObject", "name": "other"}, "type": "Warning", "reason": "KEDAScalerFailed", "message": "not mine"}]}`
	s := one(t, k, scaling.Failing)
	if f := finding(s, "trigger-failing"); f == nil || f.Detail != "dial redis://***@redis: refused" {
		t.Fatalf("findings %+v", s.Findings)
	}
	if !s.Triggers[0].Failing || s.Triggers[0].Current != "" || s.Triggers[0].Failures != 7 || len(s.Events) != 1 {
		t.Fatalf("trigger %+v, events %+v", s.Triggers[0], s.Events)
	}

	k[objectsPath] = object("", redisTrigger+`, "fallback": {"failureThreshold": 3, "replicas": 6}`, `"conditions": [{"type": "Ready", "status": "True"}, {"type": "Fallback", "status": "True"}]`)
	if s := one(t, k, scaling.Fallback); !strings.Contains(s.Why, "6 pods") {
		t.Errorf("why: %s", s.Why)
	}
}

func TestPaused(t *testing.T) {
	k := demo()
	k[objectsPath] = object(`"autoscaling.keda.sh/paused-replicas": "2"`, redisTrigger, ready)
	if s := one(t, k, scaling.Paused); finding(s, "paused") == nil || !strings.Contains(s.Why, "Paused at 2") {
		t.Fatalf("got %+v", s)
	}
}

func TestBrokenReferences(t *testing.T) {
	k := demo()
	k[objectsPath] = object("", `, "triggers": [{"type": "kafka", "authenticationRef": {"name": "kafka-creds"}}]`, ready)
	if s := one(t, k, scaling.Failing); finding(s, "auth-missing") == nil {
		t.Fatalf("findings %+v", s.Findings)
	}
	delete(k, authsPath) // not readable: don't claim it is missing
	if s := one(t, k, scaling.Healthy); finding(s, "auth-missing") != nil {
		t.Fatalf("findings %+v", s.Findings)
	}
	k = demo()
	delete(k, workerPath)
	if s := one(t, k, scaling.Failing); finding(s, "target-missing") == nil {
		t.Fatalf("findings %+v", s.Findings)
	}
}

func TestGitConflict(t *testing.T) {
	ignore := `, "ignoreDifferences": [{"group": "apps", "kind": "Deployment", "jsonPointers": ["/spec/replicas"]}]`
	respect := `, "syncPolicy": {"syncOptions": ["RespectIgnoreDifferences=true"]}`
	tests := []struct {
		name, policy, cm string
		state, code, sev string
		status           scaling.Status
	}{
		{"manual sync", "", "", "conflict", "git-conflict", "warning", scaling.Conflict},
		{"self-heal", `, "syncPolicy": {"automated": {"selfHeal": true}}`, "", "conflict", "git-conflict", "error", scaling.Conflict},
		{"self-heal disabled", `, "syncPolicy": {"automated": {"enabled": false, "selfHeal": true}}`, "", "conflict", "git-conflict", "warning", scaling.Conflict},
		{"ignored in the diff only", ignore, "", "conflict", "git-conflict-on-sync", "warning", scaling.Healthy},
		{"ignored everywhere", ignore + respect, "", "ignored", "", "", scaling.Healthy},
		{"ignored by argocd-cm", respect, `{"data": {"resource.customizations.ignoreDifferences.apps_Deployment": "jsonPointers:\n- /spec/replicas\n"}}`, "ignored", "", "", scaling.Healthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k := demo()
			k[appPath] = app(tt.policy)
			k[workerPath] = deployment("4", `{"spec": {"replicas": 1}}`)
			if tt.cm != "" {
				k["/api/v1/namespaces/argocd/configmaps/argocd-cm"] = tt.cm
			}
			s := one(t, k, tt.status)
			if s.Git.State != tt.state || *s.Git.Replicas != 1 {
				t.Fatalf("git %+v", s.Git)
			}
			if tt.code == "" {
				if len(s.Findings) != 0 {
					t.Fatalf("findings %+v", s.Findings)
				}
				return
			}
			if f := finding(s, tt.code); f == nil || f.Severity != tt.sev || f.Snippet == "" {
				t.Fatalf("findings %+v", s.Findings)
			}
		})
	}
}

// With server-side apply the object only tells while Argo CD owns the field;
// otherwise the UI passes on what the desired manifest says.
func TestGitReplicasServerSideApply(t *testing.T) {
	k := demo()
	obj := func(fields string) string {
		return `{"metadata": {"managedFields": [{"manager": "argocd-controller", "operation": "Apply", "fieldsV1": {"f:spec": {` + fields + `}}}]}, "spec": {"replicas": 4}, "status": {"replicas": 4}}`
	}
	k[workerPath] = obj(`"f:replicas": {}`)
	if s := one(t, k, scaling.Conflict); !strings.HasSuffix(s.Why, "; Git says 4") {
		t.Errorf("why: %s", s.Why)
	}

	k[workerPath] = obj(`"f:template": {}`)
	if s := one(t, k, scaling.Healthy); s.Git.State != "unknown" {
		t.Fatalf("git %+v", s.Git)
	}
	key := url.QueryEscape("apps/Deployment/shop/worker=")
	if r := status(t, k, "?replicas="+key+"2"); r.Status != scaling.Conflict || *r.Scalers[0].Git.Replicas != 2 {
		t.Fatalf("with hint: %s %+v", r.Status, r.Scalers[0].Git)
	}
	if r := status(t, k, "?replicas="+key); r.Scalers[0].Git.State != "free" {
		t.Fatalf("with empty hint: %+v", r.Scalers[0].Git)
	}
	if rec := get(k, "/api/v1/status?replicas=x", "argocd:shop"); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid hint: %d", rec.Code)
	}
}

// A plain HPA next to a ScaledObject; KEDA not installed at all.
func TestPlainHPA(t *testing.T) {
	plain := `{"metadata": {"name": "web", "namespace": "shop"}, "spec": {"scaleTargetRef": {"apiVersion": "apps/v1", "kind": "Deployment", "name": "worker"}, "minReplicas": 2, "maxReplicas": 5,
	  "metrics": [{"type": "Resource", "resource": {"name": "cpu", "target": {"type": "Utilization", "averageUtilization": 80}}}]},
	  "status": {"currentReplicas": 4, "desiredReplicas": 4, "currentMetrics": [{"type": "Resource", "resource": {"name": "cpu", "current": {"averageUtilization": 60, "averageValue": "60m"}}}]}}`
	k := demo()
	delete(k, objectsPath)
	k[hpasPath] = `{"items": [` + plain + `]}`
	r := status(t, k, "")
	if r.KEDA || r.Status != scaling.Healthy || r.Scalers[0].Triggers[0].Type != "cpu" || *r.Scalers[0].Triggers[0].Wants != 3 {
		t.Fatalf("got %+v", r)
	}
	k = demo()
	k[hpasPath] = strings.Replace(k[hpasPath], `{"items": [`, `{"items": [`+plain+`,`, 1)
	r = status(t, k, "")
	if len(r.Scalers) != 2 || r.Status != scaling.Conflict || finding(r.Scalers[0], "two-scalers") == nil {
		t.Fatalf("got %+v", r)
	}
}

func TestScaledJob(t *testing.T) {
	k := demo()
	k[objectsPath], k[hpasPath] = empty, empty
	k[jobsPath] = `{"items": [{"metadata": {"name": "report", "namespace": "shop"}, "spec": {"maxReplicaCount": 2, "triggers": [{"type": "cron"}]}, "status": {"conditions": [{"type": "Ready", "status": "True"}]}}]}`
	k["/apis/batch/v1/namespaces/shop/jobs"] = `{"items": [{"status": {"active": 1}}, {"status": {"active": 1}}, {"status": {"succeeded": 1}}]}`
	if s := one(t, k, scaling.Maxed); *s.Current != 2 || s.Target != nil {
		t.Fatalf("got %+v", s)
	}
}

func TestResourceFilter(t *testing.T) {
	for query, want := range map[string]int{
		"?group=apps&kind=Deployment&namespace=shop&name=worker":                              1,
		"?group=keda.sh&kind=ScaledObject&namespace=shop&name=worker":                         1,
		"?group=autoscaling&kind=HorizontalPodAutoscaler&namespace=shop&name=keda-hpa-worker": 1,
		"?group=apps&kind=Deployment&namespace=shop&name=web":                                 0,
		"?group=apps&kind=Deployment&namespace=other&name=worker":                             0,
	} {
		if r := status(t, demo(), query); len(r.Scalers) != want {
			t.Errorf("%s: %d scalers, want %d", query, len(r.Scalers), want)
		}
	}
}

// Autoscalers of other applications must not show up.
func TestForeignScalers(t *testing.T) {
	k := demo()
	k[appPath] = strings.ReplaceAll(app(""), `"name": "worker"`, `"name": "web"`)
	if r := status(t, k, ""); len(r.Scalers) != 0 || r.Status != scaling.None {
		t.Fatalf("got %+v", r)
	}
}

func TestErrors(t *testing.T) {
	if rec := get(demo(), "/api/v1/status", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("missing header: %d", rec.Code)
	}
	if rec := get(demo(), "/api/v1/status", "argocd:missing"); rec.Code != http.StatusNotFound {
		t.Errorf("missing app: %d", rec.Code)
	}
	k := demo()
	k[appPath] = strings.Replace(app(""), "kubernetes.default.svc", "elsewhere", 1)
	if rec := get(k, "/api/v1/status", "argocd:shop"); rec.Code != http.StatusNotImplemented {
		t.Errorf("remote cluster: %d", rec.Code)
	}
}

// An HPA that never computed a metric reports 0 desired replicas.
func TestHPAWithoutDecision(t *testing.T) {
	k := demo()
	k[hpasPath] = strings.Replace(hpa("1", "0", "1", ""), `{"type": "ScalingActive", "status": "True"}`, `{"type": "ScalingActive", "status": "False", "reason": "FailedGetExternalMetric", "message": "no"}`, 1)
	k[workerPath] = deployment("1", `{"spec": {}}`)
	if s := one(t, k, scaling.Failing); *s.Desired != 1 || finding(s, "metrics-failing") == nil {
		t.Fatalf("got %+v", s)
	}
}
