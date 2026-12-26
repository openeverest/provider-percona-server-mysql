package provider

import (
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// Shape defaults: the values Sync uses for a structural field the Instance
// leaves unset (spec 015). The same values are the uiSchema
// defaultValues and the defaults: blocks in
// definition/topologies/*/topology.yaml, and TestDefaultSourcesAgree checks
// that they agree. They are frozen from this provider's first release built
// for OpenEverest v2.0.0: changing one would reshape or reschedule running
// databases.
//
// Capacity is never defaulted, because it depends on the user's data and
// load. The engine's storage.size is required (Validate). resources left out
// or {} mean no requests or limits, on every component. The CLI and UI size
// an Instance from the default ClusterInstancePreset of its topology
// (charts/provider-percona-server-mysql/values.yaml), which the uiSchema
// pre-fills equal.
//
// schedulingPolicy is the provider's documented placement: absent gets
// defaultSchedulingPolicy, and {} means no placement rules at all (not even
// the operator's own anti-affinity).
//
// The proxy (both topologies) and the orchestrator (async) are deployed when
// absent, as if {}: the Percona operator treats running without them as
// unsafe. replicas: 0 is the explicit opt-out.
//
// spec.components.*.service is never defaulted: its absence means "not
// exposed".
const (
	// defaultTopology is group replication: Percona recommends it, and it
	// needs no Orchestrator. definition/provider.yaml declares the same
	// defaultTopology for the CLI and the UI (TestDefaultTopologyAgrees).
	defaultTopology = common.TopologyGroupReplication

	defaultEngineReplicas       int32 = 3
	defaultProxyReplicas        int32 = 3
	defaultOrchestratorReplicas int32 = 3
)

// Pod labels the Percona operator puts on every pod it runs.
const (
	labelComponent = "app.kubernetes.io/component"
	labelInstance  = "app.kubernetes.io/instance"
	labelManagedBy = "app.kubernetes.io/managed-by"
	operatorName   = "percona-server-mysql-operator"
)

// The operator's app.kubernetes.io/component value for each component's
// pods. HAProxy and MySQL Router are both "proxy".
const (
	podComponentEngine       = "database"
	podComponentProxy        = "proxy"
	podComponentOrchestrator = "orchestrator"
)

// defaultSchedulingPolicy is v1's default anti-affinity for MySQL: preferred,
// with weight 1, so that pods spread across nodes when they can and a
// minimal Instance still schedules on a single-node cluster. The Percona
// operator's own default is required anti-affinity, which leaves all but one
// MySQL and Orchestrator pod Pending on a single node.
//
// The term selects the component's pods of the same Instance: matchLabelKeys
// takes the instance label from the pod being scheduled, so the value is the
// same for every Instance and can later be declared as a Provider default.
func defaultSchedulingPolicy(podComponent string) *commonv1alpha1.SchedulingPolicy {
	return &commonv1alpha1.SchedulingPolicy{
		Affinity: &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 1,
					PodAffinityTerm: corev1.PodAffinityTerm{
						TopologyKey: corev1.LabelHostname,
						LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
							labelComponent: podComponent,
							labelManagedBy: operatorName,
						}},
						MatchLabelKeys: []string{labelInstance},
					},
				}},
			},
		},
	}
}

// effectiveTopologyType returns the Instance's configured topology type, or
// defaultTopology when spec.topology is omitted entirely.
func effectiveTopologyType(inst *corev1alpha1.Instance) string {
	if t := inst.GetTopologyType(); t != "" {
		return t
	}
	return defaultTopology
}

// defaultProxyType is MySQL Router on group replication, MySQL's native
// router, and HAProxy elsewhere.
func defaultProxyType(topology string) string {
	if topology == common.TopologyGroupReplication {
		return common.ProxyTypeRouter
	}
	return common.ProxyTypeHAProxy
}

// replicasOr returns the component's replicas, or def when unset.
func replicasOr(comp corev1alpha1.ComponentSpec, def int32) int32 {
	if comp.Replicas != nil {
		return *comp.Replicas
	}
	return def
}

// optedOut reports whether the component is turned off with replicas: 0.
func optedOut(comp corev1alpha1.ComponentSpec) bool {
	return comp.Replicas != nil && *comp.Replicas == 0
}

// resources returns the component's resources. Absent and {} both mean no
// requests or limits: capacity is never defaulted.
func resources(comp corev1alpha1.ComponentSpec) corev1.ResourceRequirements {
	if comp.Resources != nil {
		return *comp.Resources
	}
	return corev1.ResourceRequirements{}
}

// schedulingPolicyOr returns the component's scheduling policy, or the
// default for its pods when the group is absent.
func schedulingPolicyOr(comp corev1alpha1.ComponentSpec, podComponent string) *commonv1alpha1.SchedulingPolicy {
	if comp.SchedulingPolicy != nil {
		return comp.SchedulingPolicy
	}
	return defaultSchedulingPolicy(podComponent)
}
