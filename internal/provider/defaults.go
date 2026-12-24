package provider

import (
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// Values Sync uses for a field the Instance leaves unset (spec 015 §4.13).
// The same values are the uiSchema defaultValues and the defaults: blocks in
// definition/topologies/*/topology.yaml. They are frozen from OpenEverest
// v2.0.0 GA until the release that declares them as Provider defaults, which
// must reproduce them exactly: changing one would resize running databases.
//
// Each core-typed group of each component is in one of two classes:
//
//   - defaultable: absent gets the value below, and {} means "none" (no
//     requests or limits), which the default never overrides. These are the
//     resources of engine, proxy and orchestrator (the orchestrator has no
//     value yet, so absent and {} both mean none), and engine storage, which
//     is defaulted per leaf: storage: {} still gets the default size.
//   - follows absence: {} means the same as absent, and the group is never
//     defaulted. These are the schedulingPolicy of every component: both
//     leave placement to the operator's own anti-affinity.
//
// spec.components.*.service is neither: its absence means "not exposed".
const (
	defaultEngineReplicas int32 = 3
	defaultProxySize      int32 = 3
)

var (
	defaultEngineStorageSize = resource.MustParse("25Gi")

	// defaultEngineResources is v1 MySQL's "small" size for MySQL 8.4.
	defaultEngineResources = requestsEqualLimits("1", "3Gi")
	// defaultAsyncProxyResources is v1 MySQL's HAProxy size: async's
	// default proxy is HAProxy.
	defaultAsyncProxyResources = requestsEqualLimits("200m", "200Mi")
	// defaultGroupReplicationProxyResources is a development floor for MySQL
	// Router, groupreplication's default proxy, which v1 did not have. The
	// memory is the 256M the Percona operator's sample cr.yaml (and its e2e
	// suite) gives Router, in binary units; the CPU, which Percona leaves
	// unset, is HAProxy's.
	defaultGroupReplicationProxyResources = requestsEqualLimits("200m", routerMinMemory.String())

	// routerMinMemory is the smallest memory limit Validate accepts for
	// MySQL Router. A component declares one resources default whatever its
	// type, so a Router where the default is HAProxy's 200Mi must be given
	// more explicitly.
	routerMinMemory = resource.MustParse("256Mi")
)

func requestsEqualLimits(cpu, memory string) corev1.ResourceRequirements {
	list := func() corev1.ResourceList {
		return corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse(memory),
		}
	}
	return corev1.ResourceRequirements{Limits: list(), Requests: list()}
}

// engineReplicas returns the engine's replicas, or the default when unset.
func engineReplicas(engine corev1alpha1.ComponentSpec) int32 {
	if engine.Replicas != nil {
		return *engine.Replicas
	}
	return defaultEngineReplicas
}

// engineResources returns the engine's resources: the default when the group
// is absent, and exactly what the Instance sets otherwise, so {} means none.
func engineResources(engine corev1alpha1.ComponentSpec) corev1.ResourceRequirements {
	if engine.Resources != nil {
		return *engine.Resources
	}
	return *defaultEngineResources.DeepCopy()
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
// the group is absent, whatever the proxy type, and exactly what the Instance
// sets otherwise, so {} means none.
func proxyResources(proxy corev1alpha1.ComponentSpec, topology string) corev1.ResourceRequirements {
	if proxy.Resources != nil {
		return *proxy.Resources
	}
	if topology == common.TopologyGroupReplication {
		return *defaultGroupReplicationProxyResources.DeepCopy()
	}
	return *defaultAsyncProxyResources.DeepCopy()
}
