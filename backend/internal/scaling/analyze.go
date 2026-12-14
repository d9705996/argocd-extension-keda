package scaling

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/argocd"
	"github.com/kazmkorkmaz/argocd-extension-keda/backend/internal/kube"
)

// Ref identifies a Kubernetes object.
type Ref = argocd.ResourceRef

// Status is the state of a scaler, or the worst one of an application.
type Status string

const (
	Failing  Status = "failing"  // a trigger, its credentials or the target is broken
	Fallback Status = "fallback" // triggers unreadable, KEDA holds spec.fallback.replicas
	Conflict Status = "conflict" // Git or another autoscaler sets the replicas too
	Maxed    Status = "maxed"    // wants more pods than the maximum
	Paused   Status = "paused"
	Pending  Status = "pending" // not reconciled yet
	Idle     Status = "idle"    // scaled to zero, on purpose
	Healthy  Status = "healthy"
	None     Status = "none" // application without autoscaling
)

var severity = map[Status]int{Failing: 8, Fallback: 7, Conflict: 6, Maxed: 5, Paused: 4, Pending: 3, Idle: 2, Healthy: 1}

// Worst returns the state to show for several scalers.
func Worst(list []Scaler) Status {
	out := None
	for _, s := range list {
		if severity[s.Status] > severity[out] {
			out = s.Status
		}
	}
	return out
}

// Scaler is one ScaledObject (with the HPA KEDA made for it), ScaledJob or
// plain HorizontalPodAutoscaler.
type Scaler struct {
	Ref     Ref    `json:"ref"`
	Managed bool   `json:"managed"`          // deployed by this application
	HPA     string `json:"hpa,omitempty"`    // the HPA that does the scaling
	Target  *Ref   `json:"target,omitempty"` // nil for ScaledJobs
	Status  Status `json:"status"`
	// Why it runs the number of pods it runs, in a sentence.
	Why string `json:"why"`

	Min     int32  `json:"min"`
	Max     int32  `json:"max"`
	Idle    *int32 `json:"idle,omitempty"`    // spec.idleReplicaCount
	Current *int32 `json:"current,omitempty"` // pods, or running Jobs
	Ready   *int32 `json:"ready,omitempty"`
	Desired *int32 `json:"desired,omitempty"` // what the autoscaler decided

	FallbackReplicas *int32     `json:"fallbackReplicas,omitempty"`
	Formula          string     `json:"formula,omitempty"` // scalingModifiers
	PollingInterval  *int32     `json:"pollingInterval,omitempty"`
	CooldownPeriod   *int32     `json:"cooldownPeriod,omitempty"`
	LastActive       *time.Time `json:"lastActive,omitempty"`
	LastScale        *time.Time `json:"lastScale,omitempty"`

	Triggers   []Trigger   `json:"triggers"`
	Conditions []Condition `json:"conditions"`
	Git        Git         `json:"git"`
	Findings   []Finding   `json:"findings"`
	Events     []Event     `json:"events"`
	// Pods over the last hours, as far as the backend saw it. Oldest first.
	History []Point `json:"history,omitempty"`
}

// Git says whether the manifest in Git also sets the workload's replicas.
type Git struct {
	// "free": the manifest leaves replicas out. "conflict": it sets them.
	// "ignored": it sets them, but Argo CD leaves the field alone.
	// "unknown": the live object doesn't tell (server-side apply).
	// "unmanaged": this application doesn't deploy the target.
	State    string `json:"state"`
	Replicas *int32 `json:"replicas,omitempty"`
	SelfHeal bool   `json:"selfHeal,omitempty"`
}

// Finding is something to fix.
type Finding struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // error, warning, info
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Fix      string `json:"fix,omitempty"`
	Snippet  string `json:"snippet,omitempty"` // YAML to copy
}

// Options is what the analysis needs to know besides the cluster's state.
type Options struct {
	App *argocd.Application
	// Argo CD's own configuration (argocd-cm) ignores replicas of this target.
	GloballyIgnored func(Ref) bool
	// Replicas in Git by Ref.Key(), from Argo CD's desired manifests (nil
	// value: left out). Used where the live object doesn't tell.
	Git map[string]*int32
}

type analysis struct {
	ctx      context.Context
	st       *State
	live     *Cluster
	o        Options
	managed  map[string]bool  // by Ref.Key()
	byTarget map[string][]Ref // autoscalers by their target's Ref.Key()
}

// Scalers returns the application's autoscalers: those it deploys, and those
// deployed elsewhere that scale one of its workloads. Worst first.
func Scalers(ctx context.Context, st *State, live *Cluster, o Options) []Scaler {
	a := &analysis{ctx: ctx, st: st, live: live, o: o, managed: map[string]bool{}, byTarget: targets(st)}
	for _, r := range o.App.Managed() {
		a.managed[r.Key()] = true
	}
	out := []Scaler{}
	for i := range st.ScaledObjects {
		so := &st.ScaledObjects[i]
		ref, target := objectRef(so), targetOf(so.Spec.ScaleTargetRef, so.Metadata.Namespace)
		if a.managed[ref.Key()] || a.managed[target.Key()] {
			out = append(out, a.scaledObject(so, ref, target))
		}
	}
	for i := range st.HPAs {
		h := &st.HPAs[i]
		if ownerScaledObject(h) != "" {
			continue // shown as its ScaledObject
		}
		ref, target := hpaRef(h), targetOf(h.Spec.ScaleTargetRef, h.Metadata.Namespace)
		if a.managed[ref.Key()] || a.managed[target.Key()] {
			out = append(out, a.hpa(h, ref, target))
		}
	}
	for i := range st.ScaledJobs {
		sj := &st.ScaledJobs[i]
		ref := Ref{Group: KEDAGroup, Kind: "ScaledJob", Namespace: sj.Metadata.Namespace, Name: sj.Metadata.Name}
		if a.managed[ref.Key()] {
			out = append(out, a.scaledJob(sj, ref))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if x, y := severity[out[i].Status], severity[out[j].Status]; x != y {
			return x > y
		}
		return out[i].Ref.Key() < out[j].Ref.Key()
	})
	return out
}

const checkTrigger = "Check the trigger's address, credentials and network access from the keda-operator pod."

func (a *analysis) scaledObject(so *ScaledObject, ref, target Ref) Scaler {
	s := Scaler{
		Ref: ref, Managed: a.managed[ref.Key()], Target: &target,
		Min: deref(so.Spec.MinReplicaCount, 0), Max: deref(so.Spec.MaxReplicaCount, 100), Idle: so.Spec.IdleReplicaCount,
		PollingInterval: ptr(deref(so.Spec.PollingInterval, 30)), CooldownPeriod: ptr(deref(so.Spec.CooldownPeriod, 300)),
		LastActive: so.Status.LastActiveTime, Formula: so.formula(),
		Conditions: clean(so.Status.Conditions), Findings: []Finding{},
	}
	if so.Spec.Fallback != nil {
		s.FallbackReplicas = &so.Spec.Fallback.Replicas
	}
	h := a.kedaHPA(so)
	if h != nil {
		s.HPA, s.LastScale = h.Metadata.Name, h.Status.LastScaleTime
	}
	s.Triggers = objectTriggers(so, h)

	ann := so.Metadata.Annotations
	pausedAt, pausedCount := ann[annPausedCount]
	paused := pausedCount || ann[annPaused] == "true"

	events := a.live.events(a.ctx, ref.Namespace, "ScaledObject", ref.Name)
	a.missingAuth(&s, ref.Namespace, so.Spec.Triggers)
	broken := len(s.Findings) > 0

	// Trigger errors. A paused ScaledObject does not ask its triggers.
	fallback := isTrue(so.Status.Conditions, "Fallback")
	if !paused {
		unreadable := fallback
		for _, t := range s.Triggers {
			unreadable = unreadable || t.Failing
		}
		ready := condition(so.Status.Conditions, "Ready")
		notReady := ready != nil && (ready.Status == "False" || ready.Reason == "PartialTriggerError")
		if notReady || unreadable {
			f := Finding{Code: "trigger-failing", Severity: "error", Title: "KEDA can't read a trigger", Detail: lastFailure(events), Fix: checkTrigger}
			if !unreadable {
				f.Title = "The ScaledObject is not ready"
			}
			if f.Detail == "" && notReady {
				f.Detail = tidy(ready.Message)
			}
			if s.FallbackReplicas == nil {
				f.Fix += " Consider spec.fallback: it holds a safe number of pods while a trigger can't be read."
			}
			s.Findings = append(s.Findings, f)
			broken = true
		}
	}

	a.finish(&s, h, broken, events)

	if fallback && !paused && s.Status == Failing && !s.has("target-missing") && !s.has("auth-missing") {
		s.Status, s.Why = Fallback, "KEDA can't read a trigger and falls back to "+pods(deref(s.FallbackReplicas, 0))
	}
	if paused {
		annotation := annPaused
		if pausedCount {
			annotation = annPausedCount
		} else {
			pausedAt = num(s.Current)
		}
		s.Findings = append(s.Findings, Finding{Code: "paused", Severity: "warning", Title: "Autoscaling is paused at " + pausedAt,
			Detail: "The annotation " + annotation + " stops KEDA from scaling, however much work is waiting.",
			Fix:    "Remove the annotation when the maintenance is over."})
		if s.Status != Failing {
			s.Why = "Paused at " + pausedAt + " by annotation: triggers are not looked at"
			if s.Status != Conflict {
				s.Status = Paused
			}
		}
	}
	for _, x := range [][2]string{{annPausedIn, "in (to fewer pods)"}, {annPausedOut, "out (to more pods)"}} {
		if ann[x[0]] == "true" {
			s.Findings = append(s.Findings, Finding{Code: "paused-direction", Severity: "info", Title: "Scaling " + x[1] + " is paused",
				Detail: "By the annotation " + x[0] + "."})
		}
	}
	return s
}

func (a *analysis) hpa(h *HPA, ref, target Ref) Scaler {
	s := Scaler{
		Ref: ref, Managed: a.managed[ref.Key()], HPA: h.Metadata.Name, Target: &target,
		Min: deref(h.Spec.MinReplicas, 1), Max: h.Spec.MaxReplicas,
		LastScale: h.Status.LastScaleTime, Triggers: hpaTriggers(h), Conditions: []Condition{}, Findings: []Finding{},
	}
	a.finish(&s, h, false, nil)
	return s
}

func (a *analysis) scaledJob(sj *ScaledJob, ref Ref) Scaler {
	s := Scaler{
		Ref: ref, Managed: true, Min: deref(sj.Spec.MinReplicaCount, 0), Max: deref(sj.Spec.MaxReplicaCount, 100),
		PollingInterval: ptr(deref(sj.Spec.PollingInterval, 30)), LastActive: sj.Status.LastActiveTime,
		Conditions: clean(sj.Status.Conditions), Findings: []Finding{}, Triggers: []Trigger{}, Git: Git{State: "unmanaged"},
	}
	for _, t := range sj.Spec.Triggers {
		s.Triggers = append(s.Triggers, trigger(t))
	}
	if n := a.live.activeJobs(a.ctx, ref.Namespace, ref.Name); n >= 0 {
		s.Current = &n
	}
	s.Events = limitEvents(a.live.events(a.ctx, ref.Namespace, "ScaledJob", ref.Name))
	a.missingAuth(&s, ref.Namespace, sj.Spec.Triggers)
	ready := condition(sj.Status.Conditions, "Ready")
	paused := sj.Metadata.Annotations[annPaused] == "true"
	if ready != nil && ready.Status == "False" && !paused {
		f := Finding{Code: "trigger-failing", Severity: "error", Title: "The ScaledJob is not ready", Detail: lastFailure(s.Events), Fix: checkTrigger}
		if f.Detail == "" {
			f.Detail = tidy(ready.Message)
		}
		s.Findings = append(s.Findings, f)
	}
	switch {
	case len(s.Findings) > 0:
		s.Status, s.Why = Failing, s.Findings[0].Title
	case paused:
		s.Status, s.Why = Paused, "Paused by annotation: no new Jobs are started"
		s.Findings = append(s.Findings, Finding{Code: "paused", Severity: "warning", Title: "The ScaledJob is paused",
			Detail: "By the annotation " + annPaused + ".", Fix: "Remove the annotation when the maintenance is over."})
	case ready == nil:
		s.Status, s.Why = Pending, "KEDA has not processed it yet"
	case s.Current == nil:
		s.Status, s.Why = Healthy, "Ready"
	case *s.Current >= s.Max && s.Max > 0:
		s.Status, s.Why = Maxed, jobs(*s.Current)+" running, the maximum"
		s.Findings = append(s.Findings, Finding{Code: "at-max", Severity: "warning", Title: "At the maximum of " + jobs(s.Max),
			Detail: "Further work waits until a Job finishes.", Fix: "Raise maxReplicaCount if the cluster has room."})
	case *s.Current == 0:
		s.Status, s.Why = Idle, "No Jobs running"
	default:
		s.Status, s.Why = Healthy, jobs(*s.Current)+" running"
	}
	return s
}

// finish fills in everything ScaledObjects and HPAs have in common. broken:
// an error is already among the findings.
func (a *analysis) finish(s *Scaler, h *HPA, broken bool, events []Event) {
	target := *s.Target
	if h != nil {
		s.Current, s.Desired = ptr(h.Status.CurrentReplicas), ptr(h.Status.DesiredReplicas)
		s.History = a.st.history.get(h.Metadata.Namespace + "/" + h.Metadata.Name)
		s.Conditions = append(s.Conditions, clean(h.Status.Conditions)...)
		events = append(events, a.live.events(a.ctx, h.Metadata.Namespace, "HorizontalPodAutoscaler", h.Metadata.Name)...)
		sortEvents(events)
	}
	s.Events = limitEvents(events)

	w, err := a.live.workload(a.ctx, target)
	if err == nil {
		s.Current, s.Ready = ptr(w.Status.Replicas), ptr(w.Status.ReadyReplicas)
		// KEDA scales between 0 and 1 itself, without the HPA. And an HPA that
		// could not compute anything yet says 0, which it can't mean.
		if w.Spec.Replicas != nil && (h == nil || *w.Spec.Replicas == 0 || h.Status.DesiredReplicas == 0) {
			s.Desired = w.Spec.Replicas
		}
	} else if errors.Is(err, kube.ErrNotFound) {
		broken = true
		s.Findings = append(s.Findings, Finding{Code: "target-missing", Severity: "error", Title: target.Kind + " " + target.Name + " does not exist",
			Detail: "The scaler points at a workload that is not in namespace " + target.Namespace + ".", Fix: "Correct scaleTargetRef, or delete the scaler."})
	}

	var limited string // reason
	if h != nil {
		if f := hpaProblem(h); f != nil && !broken {
			broken = true
			s.Findings = append(s.Findings, *f)
		}
		if c := condition(h.Status.Conditions, "ScalingLimited"); c != nil && c.Status == "True" {
			limited = c.Reason
		}
	}
	if others := a.others(target, s.Ref); len(others) > 0 {
		s.Findings = append(s.Findings, Finding{Code: "two-scalers", Severity: "error", Title: "Another autoscaler controls the same workload",
			Detail: strings.Join(others, ", ") + " also scales " + target.Kind + " " + target.Name + "; they overwrite each other's decisions.",
			Fix:    "Keep one. A ScaledObject can hold cpu and memory triggers next to others."})
	}
	if s.Min == s.Max {
		s.Findings = append(s.Findings, Finding{Code: "min-is-max", Severity: "info", Title: fmt.Sprintf("Minimum and maximum are both %d", s.Max), Detail: "The number of pods never changes."})
	}
	a.git(s, w, target)

	top := s.decide()
	asks := ""
	if top != nil {
		asks = fmt.Sprintf("%s asks for about %d", top.label(), *top.Wants)
	}
	cur := deref(s.Current, 0)
	switch {
	case broken:
		s.Status = Failing
		for _, f := range s.Findings {
			if f.Severity == "error" && f.Code != "two-scalers" && f.Code != "git-conflict" {
				s.Why = f.Title
				break
			}
		}
		if s.Current != nil && !s.has("target-missing") {
			s.Why += "; now at " + pods(cur)
		}
	case h == nil && len(s.Conditions) == 0:
		s.Status, s.Why = Pending, "KEDA has not processed it yet"
	case limited == "TooManyReplicas":
		s.Status, s.Why = Maxed, fmt.Sprintf("At the maximum of %d", s.Max)
		f := Finding{Code: "at-max", Severity: "warning", Title: "At the maximum of " + pods(s.Max),
			Detail: "The autoscaler wants more pods than it may start.", Fix: "Raise the maximum if the cluster, and what the pods depend on, can take it."}
		if top != nil {
			s.Why += ": " + asks
			f.Detail = asks + "."
		}
		s.Findings = append(s.Findings, f)
	case s.Desired != nil && *s.Desired == 0:
		s.Status, s.Why = Idle, "Scaled to zero: no trigger is active"
	default:
		s.Status = Healthy
		switch {
		case s.Idle != nil && cur == *s.Idle && cur < s.Min:
			s.Why = fmt.Sprintf("Idle at %d: no trigger is active", cur)
		case top == nil:
			s.Why = "Waiting for metrics"
		case limited == "TooFewReplicas" || *top.Wants < s.Min:
			s.Why = fmt.Sprintf("At the minimum of %d: no trigger asks for more", max(s.Min, 1))
		case *top.Wants < cur:
			s.Why = asks + "; waits a while before removing pods"
		default:
			s.Why = asks
		}
	}
	if severity[s.Status] < severity[Conflict] {
		switch {
		case s.has("two-scalers"):
			s.Status = Conflict
			s.Why += "; another autoscaler decides too"
		case s.has("git-conflict"):
			s.Status = Conflict
			s.Why += fmt.Sprintf("; Git says %d", *s.Git.Replicas)
		}
	}
}

// hpaProblem returns what keeps an HPA from working, if anything.
func hpaProblem(h *HPA) *Finding {
	// ScalingDisabled only means that the target has 0 replicas.
	if c := condition(h.Status.Conditions, "ScalingActive"); c != nil && c.Status == "False" && c.Reason != "ScalingDisabled" {
		f := &Finding{Code: "metrics-failing", Severity: "error", Title: "The HPA can't read a metric", Detail: tidy(c.Message)}
		if strings.Contains(c.Message, "missing request for") {
			f.Title = "Containers have no resource request"
			f.Fix = "Utilization is a percentage of the request: set resources.requests on every container of the workload."
		} else if strings.Contains(c.Reason, "Resource") {
			f.Fix = "Check that metrics-server runs and that the pods are ready. Right after a start this is normal for a minute."
		}
		return f
	}
	if c := condition(h.Status.Conditions, "AbleToScale"); c != nil && c.Status == "False" && strings.HasPrefix(c.Reason, "Failed") {
		return &Finding{Code: "cannot-scale", Severity: "error", Title: "The HPA can't scale the workload", Detail: tidy(c.Message)}
	}
	return nil
}

// git finds out whether the manifest in Git sets the replicas too.
func (a *analysis) git(s *Scaler, w *workload, target Ref) {
	app := a.o.App
	switch {
	case !a.managed[target.Key()]:
		s.Git.State = "unmanaged"
		return
	case w == nil:
		s.Git.State = "unknown"
		return
	}
	s.Git.SelfHeal = app.SelfHeal()
	n, known := gitReplicas(w)
	if hint, ok := a.o.Git[target.Key()]; ok && !known {
		n, known = hint, true
	}
	if !known {
		s.Git.State = "unknown"
		return
	}
	s.Git.Replicas = n
	if n == nil || (s.Min == s.Max && *n == s.Max) {
		s.Git.State = "free"
		return
	}
	ignored := app.IgnoresReplicas(target) || (a.o.GloballyIgnored != nil && a.o.GloballyIgnored(target))
	if ignored && app.RespectsIgnoreDifferences() {
		s.Git.State = "ignored"
		return
	}
	s.Git.State = "conflict"
	f := Finding{
		Code: "git-conflict", Severity: "warning", Title: fmt.Sprintf("Git sets replicas: %d, the autoscaler sets them too", *n),
		Fix: "Delete spec.replicas from the manifest. With client-side apply, the next sync then drops to 1 pod once, until the autoscaler corrects it. To avoid that, make Argo CD leave the field alone: merge this into the Application and keep your other syncOptions.",
		Snippet: fmt.Sprintf(`spec:
  ignoreDifferences:
    - group: %s
      kind: %s
      name: %s
      jsonPointers: [/spec/replicas]
  syncPolicy:
    syncOptions: [RespectIgnoreDifferences=true]
`, target.Group, target.Kind, target.Name),
	}
	switch {
	case ignored:
		f.Code = "git-conflict-on-sync"
		f.Detail = fmt.Sprintf("The difference is ignored, but a sync still applies %d: RespectIgnoreDifferences=true is missing.", *n)
		f.Fix = "Add the sync option to those you have, or delete spec.replicas from the manifest."
		f.Snippet = "spec:\n  syncPolicy:\n    syncOptions: [RespectIgnoreDifferences=true]\n"
	case s.Git.SelfHeal:
		f.Severity = "error"
		f.Detail = fmt.Sprintf("Self-heal is on: Argo CD sets the workload back to %d whenever the autoscaler changes it, and the two keep undoing each other.", *n)
	default:
		f.Detail = fmt.Sprintf("The application is OutOfSync whenever the autoscaler picks another number, and every sync sets it back to %d.", *n)
	}
	s.Findings = append(s.Findings, f)
}

// missingAuth reports references to TriggerAuthentications that don't exist.
func (a *analysis) missingAuth(s *Scaler, namespace string, triggers []triggerSpec) {
	seen := map[string]bool{}
	for _, t := range triggers {
		if t.AuthenticationRef == nil || t.AuthenticationRef.Name == "" {
			continue
		}
		kind, set, key := "TriggerAuthentication", a.st.Auths, namespace+"/"+t.AuthenticationRef.Name
		if t.AuthenticationRef.Kind == "ClusterTriggerAuthentication" {
			kind, set, key = t.AuthenticationRef.Kind, a.st.ClusterAuths, "/"+t.AuthenticationRef.Name
		}
		if set == nil || set[key] || seen[kind+key] {
			continue
		}
		seen[kind+key] = true
		s.Findings = append(s.Findings, Finding{Code: "auth-missing", Severity: "error", Title: kind + " " + t.AuthenticationRef.Name + " does not exist",
			Detail: "The " + t.Type + " trigger refers to it for its credentials.", Fix: "Create it, or correct authenticationRef."})
	}
}

// others lists other autoscalers of the same workload.
func (a *analysis) others(target, self Ref) []string {
	var out []string
	for _, r := range a.byTarget[target.Key()] {
		if r != self {
			out = append(out, r.Kind+" "+r.Name)
		}
	}
	sort.Strings(out)
	return out
}

func targets(st *State) map[string][]Ref {
	out := map[string][]Ref{}
	for i := range st.ScaledObjects {
		so := &st.ScaledObjects[i]
		k := targetOf(so.Spec.ScaleTargetRef, so.Metadata.Namespace).Key()
		out[k] = append(out[k], objectRef(so))
	}
	for i := range st.HPAs {
		if h := &st.HPAs[i]; ownerScaledObject(h) == "" {
			k := targetOf(h.Spec.ScaleTargetRef, h.Metadata.Namespace).Key()
			out[k] = append(out[k], hpaRef(h))
		}
	}
	return out
}

func (a *analysis) kedaHPA(so *ScaledObject) *HPA {
	for i := range a.st.HPAs {
		h := &a.st.HPAs[i]
		if h.Metadata.Namespace == so.Metadata.Namespace && ownerScaledObject(h) == so.Metadata.Name {
			return h
		}
	}
	return nil
}

// decide marks the trigger that asks for the most replicas: an HPA follows
// the highest of its metrics.
func (s *Scaler) decide() *Trigger {
	var top *Trigger
	for i := range s.Triggers {
		t := &s.Triggers[i]
		if t.Wants != nil && (top == nil || *t.Wants > *top.Wants) {
			top = t
		}
	}
	if top != nil {
		top.Deciding = true
	}
	return top
}

func (s *Scaler) has(code string) bool {
	for _, f := range s.Findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func (so *ScaledObject) formula() string {
	if so.Spec.Advanced == nil {
		return ""
	}
	return so.Spec.Advanced.ScalingModifiers.Formula
}

func targetOf(t targetRef, namespace string) Ref {
	api, kind := t.APIVersion, t.Kind
	if api == "" {
		api = "apps/v1"
	}
	if kind == "" {
		kind = "Deployment"
	}
	group, _, ok := strings.Cut(api, "/")
	if !ok {
		group = ""
	}
	return Ref{Group: group, Kind: kind, Namespace: namespace, Name: t.Name}
}

func objectRef(so *ScaledObject) Ref {
	return Ref{Group: KEDAGroup, Kind: "ScaledObject", Namespace: so.Metadata.Namespace, Name: so.Metadata.Name}
}

func hpaRef(h *HPA) Ref {
	return Ref{Group: "autoscaling", Kind: "HorizontalPodAutoscaler", Namespace: h.Metadata.Namespace, Name: h.Metadata.Name}
}

func ownerScaledObject(h *HPA) string {
	for _, o := range h.Metadata.OwnerReferences {
		if o.Kind == "ScaledObject" && strings.HasPrefix(o.APIVersion, KEDAGroup+"/") {
			return o.Name
		}
	}
	return ""
}

func condition(list []Condition, t string) *Condition {
	for i := range list {
		if list[i].Type == t {
			return &list[i]
		}
	}
	return nil
}

func isTrue(list []Condition, t string) bool {
	c := condition(list, t)
	return c != nil && c.Status == "True"
}

func clean(list []Condition) []Condition {
	out := make([]Condition, 0, len(list))
	for _, c := range list {
		c.Message = tidy(c.Message)
		out = append(out, c)
	}
	return out
}

// lastFailure returns the newest warning: KEDA puts the real cause there, its
// conditions only say that something failed.
func lastFailure(events []Event) string {
	first := ""
	for _, e := range events {
		if e.Type != "Warning" {
			continue
		}
		if strings.HasPrefix(e.Reason, "KEDAScaler") {
			return e.Message
		}
		if first == "" {
			first = e.Message
		}
	}
	return first
}

func limitEvents(ev []Event) []Event {
	if ev == nil {
		return []Event{}
	}
	return ev[:min(len(ev), maxEvents)]
}

func ptr[T any](v T) *T { return &v }

func deref(p *int32, def int32) int32 {
	if p == nil {
		return def
	}
	return *p
}

func num(p *int32) string {
	if p == nil {
		return "an unknown number"
	}
	return fmt.Sprint(*p)
}

func pods(n int32) string { return count(n, "pod") }

func jobs(n int32) string { return count(n, "Job") }

func count(n int32, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
