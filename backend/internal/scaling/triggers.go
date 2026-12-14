package scaling

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Trigger is one reason to scale: a KEDA trigger or an HPA metric.
type Trigger struct {
	Type    string `json:"type"` // kafka, cron, cpu, ...
	Name    string `json:"name,omitempty"`
	Metric  string `json:"metric,omitempty"`
	Current string `json:"current,omitempty"`
	Target  string `json:"target,omitempty"`
	// How Current and Target are meant: per pod, in total, or % of the request.
	Unit string `json:"unit,omitempty"`
	// Replicas this trigger alone asks for, before min and max. Recalculated
	// from the HPA's values the way the HPA does, so approximate.
	Wants    *int32            `json:"wants,omitempty"`
	Deciding bool              `json:"deciding,omitempty"` // asks for the most
	Failing  bool              `json:"failing,omitempty"`
	Failures int32             `json:"failures,omitempty"`
	Auth     string            `json:"auth,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

func (t *Trigger) label() string {
	if t.Name != "" {
		return t.Name + " (" + t.Type + ")"
	}
	return t.Type
}

func trigger(t triggerSpec) Trigger {
	out := Trigger{Type: t.Type, Name: t.Name, Metadata: redact(t.Metadata)}
	if t.AuthenticationRef != nil {
		out.Auth = t.AuthenticationRef.Name
	}
	return out
}

// objectTriggers joins a ScaledObject's triggers with the values its HPA has
// for them. KEDA names the external metric of trigger n "s<n>-...".
func objectTriggers(so *ScaledObject, h *HPA) []Trigger {
	out := []Trigger{}
	used := map[int]bool{}
	var metrics []Trigger
	if h != nil {
		metrics = hpaTriggers(h)
	}
	for i, spec := range so.Spec.Triggers {
		t := trigger(spec)
		prefix := "s" + strconv.Itoa(i) + "-"
		resource := spec.Type == "cpu" || spec.Type == "memory"
		for j, m := range metrics {
			if used[j] || !(strings.HasPrefix(m.Metric, prefix) || (resource && m.Metric == spec.Type)) {
				continue
			}
			used[j] = true
			t.Metric, t.Current, t.Target, t.Unit, t.Wants = m.Metric, m.Current, m.Target, m.Unit, m.Wants
			break
		}
		if t.Metric == "" {
			for _, n := range so.Status.ExternalMetricNames {
				if strings.HasPrefix(n, prefix) {
					t.Metric = n
				}
			}
		}
		if hs, ok := so.Status.Health[t.Metric]; ok && hs.Status == "Failing" {
			t.Failing, t.Failures = true, deref(hs.NumberOfFailures, 0)
			t.Current, t.Wants = "", nil // with a fallback, KEDA makes up a value
		}
		out = append(out, t)
	}
	if so.formula() != "" { // scalingModifiers: one composite metric decides
		for j, m := range metrics {
			if !used[j] {
				m.Type, m.Name = "formula", ""
				out = append(out, m)
			}
		}
	}
	return out
}

func hpaTriggers(h *HPA) []Trigger {
	out := []Trigger{}
	current := map[string]*metricValue{}
	for i := range h.Status.CurrentMetrics {
		if key, _, cur := h.Status.CurrentMetrics[i].parts(); key != "" {
			current[key] = cur
		}
	}
	for i := range h.Spec.Metrics {
		m := &h.Spec.Metrics[i]
		key, target, _ := m.parts()
		if key == "" || target == nil {
			continue
		}
		t := Trigger{Type: strings.ToLower(m.Type), Metric: m.name()}
		if m.Resource != nil || m.ContainerResource != nil {
			t.Type = m.name()
		}
		if m.ContainerResource != nil {
			t.Name = m.ContainerResource.Container
		}
		cur := current[key]
		if h.Status.CurrentReplicas == 0 {
			cur = nil // values of a workload without pods are left-overs
		}
		t.values(target, cur, h.Status.CurrentReplicas)
		out = append(out, t)
	}
	return out
}

func (m *metric) name() string {
	switch {
	case m.Resource != nil:
		return m.Resource.Name
	case m.ContainerResource != nil:
		return m.ContainerResource.Name
	case m.External != nil:
		return m.External.Metric.Name
	case m.Pods != nil:
		return m.Pods.Metric.Name
	case m.Object != nil:
		return m.Object.Metric.Name
	}
	return ""
}

// parts returns what identifies the metric in spec and status, and its values.
func (m *metric) parts() (key string, target, current *metricValue) {
	key = m.Type + "/" + m.name()
	switch {
	case m.Resource != nil:
		return key, m.Resource.Target, m.Resource.Current
	case m.ContainerResource != nil:
		return key + "/" + m.ContainerResource.Container, m.ContainerResource.Target, m.ContainerResource.Current
	case m.External != nil:
		return key, m.External.Target, m.External.Current
	case m.Pods != nil:
		return key, m.Pods.Target, m.Pods.Current
	case m.Object != nil:
		return key, m.Object.Target, m.Object.Current
	}
	return "", nil, nil
}

// tolerance is the HPA's default: smaller deviations change nothing.
const tolerance = 0.1

// values fills in current, target and the replicas they ask for.
func (t *Trigger) values(target, cur *metricValue, replicas int32) {
	var c, g float64
	var ok bool
	switch {
	case target.Type == "Utilization" && target.AverageUtilization != nil:
		t.Unit, t.Target = "% of request", fmt.Sprint(*target.AverageUtilization)
		if cur != nil && cur.AverageUtilization != nil {
			t.Current = fmt.Sprint(*cur.AverageUtilization)
			c, g, ok = float64(*cur.AverageUtilization), float64(*target.AverageUtilization), true
		}
	case target.Type == "Value":
		t.Unit, t.Target = "in total", formatQuantity(target.Value)
		if cur != nil && cur.Value != "" {
			t.Current = formatQuantity(cur.Value)
			c, g, ok = pair(cur.Value, target.Value)
		}
	default:
		t.Unit, t.Target = "per pod", formatQuantity(target.AverageValue)
		if cur != nil && cur.AverageValue != "" {
			t.Current = formatQuantity(cur.AverageValue)
			c, g, ok = pair(cur.AverageValue, target.AverageValue)
		}
	}
	if !ok || g <= 0 || replicas <= 0 {
		return
	}
	ratio, n := c/g, float64(replicas)
	if math.Abs(ratio-1) > tolerance {
		// Averages are rounded up to the next 1/1000: don't let that add a pod.
		n = math.Ceil(ratio*n - 0.01)
	}
	t.Wants = ptr(int32(min(max(n, 0), math.MaxInt32)))
}

func pair(a, b string) (float64, float64, bool) {
	x, ok1 := parseQuantity(a)
	y, ok2 := parseQuantity(b)
	return x, y, ok1 && ok2
}

var sensitiveKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|credential|connection|apikey|accesskey|sharedkey|sas|header)`)

// redact hides values that should not be in trigger metadata but sometimes
// are. "...FromEnv" keys only name a variable.
func redact(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if sensitiveKey.MatchString(k) && !strings.HasSuffix(k, "FromEnv") {
			v = "(hidden)"
		}
		out[k] = stripCredentials(v)
	}
	return out
}
