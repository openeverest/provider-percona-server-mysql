package provider

import (
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// Every value Sync uses for a field the Instance leaves unset (spec 015
// §4.13). The same values are the uiSchema defaultValues and the defaults:
// blocks in definition/topologies/*/topology.yaml, and TestDefaultSourcesAgree
// checks that the three agree. They are frozen from this provider's first
// release built for OpenEverest v2.0.0 until the release that declares them
// as Provider defaults, which must reproduce them exactly: changing one would
// resize or reschedule running databases.
//
// Every core-typed group of every component is defaultable: when absent it
// gets the value below, and {} means "none", which the default never
// overrides. resources and schedulingPolicy are atomic: {} means no requests
// or limits, and no placement rules (not even the operator's own
// anti-affinity). storage is defaulted per leaf, so storage: {} still gets
// the default size, and storageClass is never defaulted.
//
// The proxy (both topologies) and the orchestrator (async) are deployed with
// their defaults when absent, as if {}: the Percona operator treats running
// without them as unsafe. replicas: 0 is the explicit opt-out.
//
// spec.components.*.service is never defaulted: its absence means "not
// exposed".
const (
	// defaultTopology is group replication: Percona recommends it, and it
	// needs no Orchestrator.
	defaultTopology = common.TopologyGroupReplication

	defaultEngineReplicas       int32 = 3
	defaultProxyReplicas        int32 = 3
	defaultOrchestratorReplicas int32 = 3
)

// Defaults set limits only: Kubernetes copies a missing request from its
// limit.
var (
	defaultEngineStorageSize = resource.MustParse("25Gi")

	// defaultEngineResources is v1 MySQL's "small" size for MySQL 8.4.
	defaultEngineResources = limits("1", "3Gi")
	// defaultAsyncProxyResources is v1 MySQL's HAProxy size: async's
	// default proxy is HAProxy. It applies whatever the proxy type.
	defaultAsyncProxyResources = limits("200m", "200Mi")
	// defaultGroupReplicationProxyResources is a development floor for MySQL
	// Router, groupreplication's default proxy, which v1 did not have. The
	// memory is the 256M the Percona operator's sample cr.yaml (and its e2e
	// suite) gives Router, in binary units; the CPU, which Percona leaves
	// unset, is HAProxy's. It applies whatever the proxy type.
	defaultGroupReplicationProxyResources = limits("200m", "256Mi")
	// defaultOrchestratorResources is the memory limit of the Percona
	// operator's sample cr.yaml (512M, in binary units). Percona sets no CPU.
	defaultOrchestratorResources = limits("", "512Mi")
)

// limits returns resource requirements with the given limits and no
// requests. An empty value is left out.
func limits(cpu, memory string) corev1.ResourceRequirements {
	list := corev1.ResourceList{}
	if cpu != "" {
		list[corev1.ResourceCPU] = resource.MustParse(cpu)
	}
	if memory != "" {
		list[corev1.ResourceMemory] = resource.MustParse(memory)
	}
	return corev1.ResourceRequirements{Limits: list}
}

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

// resourcesOr returns the component's resources: def when the group is
// absent, and exactly what the Instance sets otherwise, so {} means none.
func resourcesOr(comp corev1alpha1.ComponentSpec, def corev1.ResourceRequirements) corev1.ResourceRequirements {
	if comp.Resources != nil {
		return *comp.Resources
	}
	return *def.DeepCopy()
}

// schedulingPolicyOr returns the component's scheduling policy, or the
// default for its pods when the group is absent.
func schedulingPolicyOr(comp corev1alpha1.ComponentSpec, podComponent string) *commonv1alpha1.SchedulingPolicy {
	if comp.SchedulingPolicy != nil {
		return comp.SchedulingPolicy
	}
	return defaultSchedulingPolicy(podComponent)
}

// engineResources returns the engine's resources.
func engineResources(engine corev1alpha1.ComponentSpec) corev1.ResourceRequirements {
	return resourcesOr(engine, defaultEngineResources)
}

// engineStorageSize returns the engine's storage size, or the default when
// storage or its size is unset. storage: {} decodes to a zero size, so it gets
// the default size too.
func engineStorageSize(engine corev1alpha1.ComponentSpec) resource.Quantity {
	if engine.Storage != nil && !engine.Storage.Size.IsZero() {
		return engine.Storage.Size
	}
	return defaultEngineStorageSize.DeepCopy()
}

// proxyResources returns the proxy's resources: the topology's default when
// the group is absent, whatever the proxy type.
func proxyResources(proxy corev1alpha1.ComponentSpec, topology string) corev1.ResourceRequirements {
	if topology == common.TopologyGroupReplication {
		return resourcesOr(proxy, defaultGroupReplicationProxyResources)
	}
	return resourcesOr(proxy, defaultAsyncProxyResources)
}
