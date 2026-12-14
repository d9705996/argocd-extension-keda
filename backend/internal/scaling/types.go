// Package scaling reads KEDA's objects and HorizontalPodAutoscalers and
// explains, per workload, why it runs the number of pods it runs.
package scaling

import (
	"encoding/json"
	"time"
)

const (
	KEDAGroup        = "keda.sh"
	annPaused        = "autoscaling.keda.sh/paused"
	annPausedCount   = "autoscaling.keda.sh/paused-replicas"
	annPausedIn      = "autoscaling.keda.sh/paused-scale-in"
	annPausedOut     = "autoscaling.keda.sh/paused-scale-out"
	annLastApplied   = "kubectl.kubernetes.io/last-applied-configuration"
	argocdSSAManager = "argocd-controller"
)

type OwnerRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

type ObjectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	Generation        int64             `json:"generation"`
	ResourceVersion   string            `json:"resourceVersion"`
	Annotations       map[string]string `json:"annotations"`
	OwnerReferences   []OwnerRef        `json:"ownerReferences"`
	CreationTimestamp *time.Time        `json:"creationTimestamp"`
}

type Condition struct {
	Type               string     `json:"type"`
	Status             string     `json:"status"`
	Reason             string     `json:"reason,omitempty"`
	Message            string     `json:"message,omitempty"`
	LastTransitionTime *time.Time `json:"lastTransitionTime,omitempty"`
}

type targetRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

type authRef struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // TriggerAuthentication (default) or ClusterTriggerAuthentication
}

type triggerSpec struct {
	Type              string            `json:"type"`
	Name              string            `json:"name"`
	MetricType        string            `json:"metricType"`
	Metadata          map[string]string `json:"metadata"`
	AuthenticationRef *authRef          `json:"authenticationRef"`
}

// ScaledObject is the part of keda.sh/v1alpha1 ScaledObject the backend reads.
type ScaledObject struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		ScaleTargetRef   targetRef `json:"scaleTargetRef"`
		PollingInterval  *int32    `json:"pollingInterval"`
		CooldownPeriod   *int32    `json:"cooldownPeriod"`
		IdleReplicaCount *int32    `json:"idleReplicaCount"`
		MinReplicaCount  *int32    `json:"minReplicaCount"`
		MaxReplicaCount  *int32    `json:"maxReplicaCount"`
		Fallback         *struct {
			FailureThreshold int32 `json:"failureThreshold"`
			Replicas         int32 `json:"replicas"`
		} `json:"fallback"`
		Advanced *struct {
			HPAConfig *struct {
				Name string `json:"name"`
			} `json:"horizontalPodAutoscalerConfig"`
			ScalingModifiers struct {
				Formula string `json:"formula"`
			} `json:"scalingModifiers"`
		} `json:"advanced"`
		Triggers []triggerSpec `json:"triggers"`
	} `json:"spec"`
	Status struct {
		HPAName             string      `json:"hpaName"`
		LastActiveTime      *time.Time  `json:"lastActiveTime"`
		ExternalMetricNames []string    `json:"externalMetricNames"`
		Conditions          []Condition `json:"conditions"`
		Health              map[string]struct {
			NumberOfFailures *int32 `json:"numberOfFailures"`
			Status           string `json:"status"`
		} `json:"health"`
	} `json:"status"`
}

// ScaledJob is the part of keda.sh/v1alpha1 ScaledJob the backend reads.
type ScaledJob struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		PollingInterval *int32        `json:"pollingInterval"`
		MinReplicaCount *int32        `json:"minReplicaCount"`
		MaxReplicaCount *int32        `json:"maxReplicaCount"`
		Triggers        []triggerSpec `json:"triggers"`
	} `json:"spec"`
	Status struct {
		LastActiveTime *time.Time  `json:"lastActiveTime"`
		Conditions     []Condition `json:"conditions"`
	} `json:"status"`
}

type metricValue struct {
	Type               string `json:"type"` // target only: Utilization, Value, AverageValue
	Value              string `json:"value"`
	AverageValue       string `json:"averageValue"`
	AverageUtilization *int32 `json:"averageUtilization"`
}

type metricIdent struct {
	Name string `json:"name"`
}

// metric is one entry of spec.metrics (Target set) or status.currentMetrics
// (Current set).
type metric struct {
	Type     string `json:"type"`
	Resource *struct {
		Name    string       `json:"name"`
		Target  *metricValue `json:"target"`
		Current *metricValue `json:"current"`
	} `json:"resource"`
	ContainerResource *struct {
		Name      string       `json:"name"`
		Container string       `json:"container"`
		Target    *metricValue `json:"target"`
		Current   *metricValue `json:"current"`
	} `json:"containerResource"`
	External *struct {
		Metric  metricIdent  `json:"metric"`
		Target  *metricValue `json:"target"`
		Current *metricValue `json:"current"`
	} `json:"external"`
	Pods *struct {
		Metric  metricIdent  `json:"metric"`
		Target  *metricValue `json:"target"`
		Current *metricValue `json:"current"`
	} `json:"pods"`
	Object *struct {
		Metric  metricIdent  `json:"metric"`
		Target  *metricValue `json:"target"`
		Current *metricValue `json:"current"`
	} `json:"object"`
}

// HPA is the part of autoscaling/v2 HorizontalPodAutoscaler the backend reads.
type HPA struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		ScaleTargetRef targetRef `json:"scaleTargetRef"`
		MinReplicas    *int32    `json:"minReplicas"`
		MaxReplicas    int32     `json:"maxReplicas"`
		Metrics        []metric  `json:"metrics"`
	} `json:"spec"`
	Status struct {
		CurrentReplicas int32       `json:"currentReplicas"`
		DesiredReplicas int32       `json:"desiredReplicas"`
		LastScaleTime   *time.Time  `json:"lastScaleTime"`
		CurrentMetrics  []metric    `json:"currentMetrics"`
		Conditions      []Condition `json:"conditions"`
	} `json:"status"`
}

// named is an object of which only the metadata matters. For
// TriggerAuthentications: whether a referenced one exists, never its contents.
type named struct {
	Metadata ObjectMeta `json:"metadata"`
}

// workload is what the backend reads of a scale target.
type workload struct {
	Metadata struct {
		Annotations   map[string]string `json:"annotations"`
		ManagedFields []struct {
			Manager   string          `json:"manager"`
			Operation string          `json:"operation"`
			FieldsV1  json.RawMessage `json:"fieldsV1"`
		} `json:"managedFields"`
	} `json:"metadata"`
	Spec struct {
		Replicas *int32 `json:"replicas"`
	} `json:"spec"`
	Status struct {
		Replicas      int32 `json:"replicas"`
		ReadyReplicas int32 `json:"readyReplicas"`
	} `json:"status"`
}

// Event is a recent Kubernetes event of a scaler.
type Event struct {
	Time    *time.Time `json:"time,omitempty"`
	Type    string     `json:"type"`
	Reason  string     `json:"reason"`
	Message string     `json:"message"`
	Count   int32      `json:"count,omitempty"`
}

// State is every autoscaling object of a cluster.
type State struct {
	KEDA          bool // KEDA's API is installed
	ScaledObjects []ScaledObject
	ScaledJobs    []ScaledJob
	HPAs          []HPA
	// Existing TriggerAuthentications ("ns/name") and
	// ClusterTriggerAuthentications ("/name"); nil when they can't be read.
	Auths        map[string]bool
	ClusterAuths map[string]bool

	history *history // nil without a cache
}
