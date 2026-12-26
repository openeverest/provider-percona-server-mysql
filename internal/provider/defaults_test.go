package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

const (
	topologiesDir = "../../definition/topologies"
	valuesPath    = "../../charts/provider-percona-server-mysql/values.yaml"
)

func TestEngineDefaults(t *testing.T) {
	t.Parallel()

	assert.Equal(t, int32(3), replicasOr(corev1alpha1.ComponentSpec{}, defaultEngineReplicas))
	assert.Equal(t, int32(1), replicasOr(corev1alpha1.ComponentSpec{Replicas: new(int32(1))}, defaultEngineReplicas))
}

// withLimits returns resource requirements with the given limits and no
// requests. An empty value is left out.
func withLimits(cpu, memory string) *corev1.ResourceRequirements {
	list := corev1.ResourceList{}
	if cpu != "" {
		list[corev1.ResourceCPU] = resource.MustParse(cpu)
	}
	if memory != "" {
		list[corev1.ResourceMemory] = resource.MustParse(memory)
	}
	return &corev1.ResourceRequirements{Limits: list}
}

// TestResources checks that capacity is never defaulted: absent and {} both
// mean no requests or limits, on every component.
func TestResources(t *testing.T) {
	t.Parallel()

	set := withLimits("2", "8Gi")
	limitsAndRequests := corev1.ResourceRequirements{Limits: set.Limits, Requests: withLimits("1", "4Gi").Limits}
	for _, tt := range []struct {
		name      string
		resources *corev1.ResourceRequirements
		want      corev1.ResourceRequirements
	}{
		{name: "absent means none", want: corev1.ResourceRequirements{}},
		{name: "{} means none", resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
		{name: "set is kept", resources: set, want: *set},
		{name: "requests are kept as set", resources: &limitsAndRequests, want: limitsAndRequests},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, resources(corev1alpha1.ComponentSpec{Resources: tt.resources}))
		})
	}
}

func TestValidateEngine(t *testing.T) {
	t.Parallel()

	sized := &corev1alpha1.Storage{Size: resource.MustParse("25Gi")}
	memory := withLimits("", "3Gi")
	for _, tt := range []struct {
		name         string
		replicas     *int32
		resources    *corev1.ResourceRequirements
		storage      *corev1alpha1.Storage
		want         []string
		wantWarnings []string
	}{
		{name: "unset replicas are allowed: Sync defaults them", resources: memory, storage: sized},
		{name: "one replica is allowed", replicas: new(int32(1)), resources: memory, storage: sized},
		{name: "zero replicas are rejected", replicas: new(int32(0)), resources: memory, storage: sized, want: []string{"spec.components[engine].replicas"}},
		{name: "negative replicas are rejected", replicas: new(int32(-1)), resources: memory, storage: sized, want: []string{"spec.components[engine].replicas"}},
		{name: "absent storage is rejected: its size is required", resources: memory, want: []string{"spec.components[engine].storage.size"}},
		{name: "storage {} is rejected", resources: memory, storage: &corev1alpha1.Storage{}, want: []string{"spec.components[engine].storage.size"}},
		{
			name:      "a storage class alone is rejected",
			resources: memory,
			storage:   &corev1alpha1.Storage{StorageClass: new("fast")},
			want:      []string{"spec.components[engine].storage.size"},
		},
		{name: "absent resources are allowed, with a warning", storage: sized, wantWarnings: []string{engineNoMemoryLimitWarning}},
		{name: "{} resources mean none, with a warning", resources: &corev1.ResourceRequirements{}, storage: sized, wantWarnings: []string{engineNoMemoryLimitWarning}},
		{name: "a memory limit alone is enough", resources: memory, storage: sized},
		{name: "a CPU limit alone needs a memory limit", resources: withLimits("1", ""), storage: sized, want: []string{"spec.components[engine].resources.limits.memory"}},
		{
			name:      "requests alone need a memory limit",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}},
			storage:   sized,
			want:      []string{"spec.components[engine].resources.limits.memory"},
		},
		{
			name: "a request above its limit is rejected",
			resources: &corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("2Gi")},
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
			},
			storage: sized,
			want:    []string{"spec.components[engine].resources.requests.cpu"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {Replicas: tt.replicas, Resources: tt.resources, Storage: tt.storage},
			})
			errs, warnings := validateEngine(inst)
			var got []string
			for _, err := range errs {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantWarnings, warnings)
		})
	}
}

// syncCluster runs Sync on an Instance with the given topology and components,
// against the Provider spec the chart ships, and returns the
// PerconaServerMySQL it applies.
func syncCluster(t *testing.T, topology string, components map[string]corev1alpha1.ComponentSpec) *psv1.PerconaServerMySQL {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	require.NoError(t, backupv1alpha1.AddToScheme(scheme))
	require.NoError(t, monitoringv1alpha1.AddToScheme(scheme))
	require.NoError(t, psv1.AddToScheme(scheme))

	data, err := os.ReadFile(providerSpecPath)
	require.NoError(t, err)
	provider := &corev1alpha1.Provider{}
	require.NoError(t, yaml.Unmarshal(data, provider))
	provider.Name = common.ProviderName

	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "team-a", UID: "instance-uid"},
		Spec: corev1alpha1.InstanceSpec{
			ProviderRef: commonv1alpha1.ObjectRef{Name: common.ProviderName},
			Components:  components,
		},
	}
	if topology != "" {
		in.Spec.Topology = &corev1alpha1.TopologySpec{Type: topology}
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(in, provider).Build()
	c := controller.NewContext(context.Background(), cl, in, provider.Name)
	require.NoError(t, New().Sync(c))

	cluster := &psv1.PerconaServerMySQL{}
	require.NoError(t, c.Get(cluster, in.Name))
	return cluster
}

func volumeSize(t *testing.T, cluster *psv1.PerconaServerMySQL) string {
	t.Helper()
	require.NotNil(t, cluster.Spec.MySQL.VolumeSpec)
	require.NotNil(t, cluster.Spec.MySQL.VolumeSpec.PersistentVolumeClaim)
	size := cluster.Spec.MySQL.VolumeSpec.PersistentVolumeClaim.Resources.Requests[corev1.ResourceStorage]
	return size.String()
}

// preferredAntiAffinity is the default placement of a component's pods.
func preferredAntiAffinity(podComponent string) *psv1.PodAffinity {
	return &psv1.PodAffinity{Advanced: defaultSchedulingPolicy(podComponent).Affinity}
}

// minimalEngine is the smallest engine an Instance can have: its storage
// size, which is required.
func minimalEngine() corev1alpha1.ComponentSpec {
	return corev1alpha1.ComponentSpec{Storage: &corev1alpha1.Storage{Size: resource.MustParse("25Gi")}}
}

// TestSyncMinimalInstance checks what a minimal Instance, an engine with only
// its storage size, gets on each topology: the shape defaults of spec 015,
// with the proxy and, on async, the orchestrator deployed, and no requests or
// limits on any component.
func TestSyncMinimalInstance(t *testing.T) {
	t.Parallel()

	minimal := func() map[string]corev1alpha1.ComponentSpec {
		return map[string]corev1alpha1.ComponentSpec{common.ComponentEngine: minimalEngine()}
	}
	none := corev1.ResourceRequirements{}

	t.Run("groupreplication is the default topology", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, "", minimal())
		assert.Equal(t, psv1.ClusterTypeGR, cluster.Spec.MySQL.ClusterType)
	})

	t.Run("groupreplication", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyGroupReplication, minimal())

		assert.Equal(t, []string{finalizerDeletePodsInOrder, finalizerDeleteMySQLPVC}, cluster.Finalizers)
		assert.Equal(t, psv1.ClusterTypeGR, cluster.Spec.MySQL.ClusterType)
		assert.Equal(t, int32(3), cluster.Spec.MySQL.Size)
		assert.Equal(t, none, cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))
		assert.Equal(t, preferredAntiAffinity(podComponentEngine), cluster.Spec.MySQL.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Proxy)
		require.NotNil(t, cluster.Spec.Proxy.Router)
		assert.True(t, cluster.Spec.Proxy.Router.Enabled)
		assert.False(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.Router.Size)
		assert.Equal(t, none, cluster.Spec.Proxy.Router.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentProxy), cluster.Spec.Proxy.Router.Affinity)
	})

	t.Run("async", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyAsync, minimal())

		assert.Equal(t, psv1.ClusterTypeAsync, cluster.Spec.MySQL.ClusterType)
		assert.Equal(t, int32(3), cluster.Spec.MySQL.Size)
		assert.Equal(t, none, cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))
		assert.Equal(t, preferredAntiAffinity(podComponentEngine), cluster.Spec.MySQL.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Orchestrator)
		assert.True(t, cluster.Spec.Orchestrator.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Orchestrator.Size)
		assert.Equal(t, none, cluster.Spec.Orchestrator.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentOrchestrator), cluster.Spec.Orchestrator.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Proxy)
		require.NotNil(t, cluster.Spec.Proxy.HAProxy)
		assert.True(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cluster.Spec.Proxy.Router.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.HAProxy.Size)
		assert.Equal(t, none, cluster.Spec.Proxy.HAProxy.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentProxy), cluster.Spec.Proxy.HAProxy.Affinity)
	})

	t.Run("the set size, class and resources are kept", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine: {
				Resources: withLimits("2", "8Gi"),
				Storage:   &corev1alpha1.Storage{Size: resource.MustParse("100Gi"), StorageClass: new("fast")},
			},
			common.ComponentProxy: {Resources: withLimits("200m", "256Mi")},
		})
		assert.Equal(t, *withLimits("2", "8Gi"), cluster.Spec.MySQL.Resources)
		assert.Equal(t, "100Gi", volumeSize(t, cluster))
		assert.Equal(t, new("fast"), cluster.Spec.MySQL.VolumeSpec.PersistentVolumeClaim.StorageClassName)
		assert.Equal(t, *withLimits("200m", "256Mi"), cluster.Spec.Proxy.Router.Resources)
	})

	t.Run("an absent component is the same as {}", func(t *testing.T) {
		t.Parallel()
		for _, topology := range []string{common.TopologyAsync, common.TopologyGroupReplication} {
			every := map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: minimalEngine(),
				common.ComponentProxy:  {},
			}
			if topology == common.TopologyAsync {
				every[common.ComponentOrchestrator] = corev1alpha1.ComponentSpec{}
			}
			assert.Equal(t, syncCluster(t, topology, every).Spec, syncCluster(t, topology, minimal()).Spec, topology)
		}
	})

	t.Run("replicas 0 opts out of the proxy and the orchestrator", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine:       minimalEngine(),
			common.ComponentOrchestrator: {Replicas: new(int32(0))},
			common.ComponentProxy:        {Replicas: new(int32(0))},
		})
		assert.True(t, cluster.Spec.Unsafe.Proxy)
		assert.False(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cluster.Spec.Proxy.Router.Enabled)
		assert.True(t, cluster.Spec.Unsafe.Orchestrator)
		assert.False(t, cluster.Spec.Orchestrator.Enabled)
	})
}

// TestSyncEmptyGroups checks what {} means for each core-typed group:
// resources {} and schedulingPolicy {} mean none.
func TestSyncEmptyGroups(t *testing.T) {
	t.Parallel()

	none := &psv1.PodAffinity{TopologyKey: new(psv1.AffinityTopologyKeyNone)}
	for _, topology := range []string{common.TopologyAsync, common.TopologyGroupReplication} {
		t.Run(topology, func(t *testing.T) {
			t.Parallel()

			empty := func() corev1alpha1.ComponentSpec {
				return corev1alpha1.ComponentSpec{
					Resources:        &corev1.ResourceRequirements{},
					SchedulingPolicy: &commonv1alpha1.SchedulingPolicy{},
				}
			}
			engine := empty()
			engine.Storage = minimalEngine().Storage
			components := map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: engine,
				common.ComponentProxy:  empty(),
			}
			if topology == common.TopologyAsync {
				components[common.ComponentOrchestrator] = empty()
			}
			got := syncCluster(t, topology, components)

			assert.Equal(t, corev1.ResourceRequirements{}, got.Spec.MySQL.Resources, "engine resources {} means none")
			assert.Equal(t, none, got.Spec.MySQL.Affinity, "engine schedulingPolicy {} means none")

			proxy := got.Spec.Proxy.Router.PodSpec
			if topology == common.TopologyAsync {
				proxy = got.Spec.Proxy.HAProxy.PodSpec
				assert.Equal(t, corev1.ResourceRequirements{}, got.Spec.Orchestrator.Resources, "orchestrator resources {} means none")
				assert.Equal(t, none, got.Spec.Orchestrator.Affinity, "orchestrator schedulingPolicy {} means none")
			}
			assert.Equal(t, corev1.ResourceRequirements{}, proxy.Resources, "proxy resources {} means none")
			assert.Equal(t, none, proxy.Affinity, "proxy schedulingPolicy {} means none")
		})
	}
}

// goDefaults returns, per component, the shape defaults Sync uses on a
// topology, written as the partial ComponentSpec a defaults: block holds.
func goDefaults(topology string) map[string]corev1alpha1.ComponentSpec {
	out := map[string]corev1alpha1.ComponentSpec{
		common.ComponentEngine: {
			Replicas:         new(defaultEngineReplicas),
			SchedulingPolicy: defaultSchedulingPolicy(podComponentEngine),
		},
		common.ComponentProxy: {
			Type:             defaultProxyType(topology),
			Replicas:         new(defaultProxyReplicas),
			SchedulingPolicy: defaultSchedulingPolicy(podComponentProxy),
		},
	}
	if topology == common.TopologyAsync {
		out[common.ComponentOrchestrator] = corev1alpha1.ComponentSpec{
			Replicas:         new(defaultOrchestratorReplicas),
			SchedulingPolicy: defaultSchedulingPolicy(podComponentOrchestrator),
		}
	}
	return out
}

// topologyFile is the part of definition/topologies/*/topology.yaml the
// default sources live in.
type topologyFile struct {
	Config struct {
		Components map[string]struct {
			Defaults map[string]any `json:"defaults"`
		} `json:"components"`
	} `json:"config"`
	UI map[string]any `json:"ui"`
}

// uiDefaults walks a uiSchema and returns the defaultValue of every field
// under spec.components, keyed by its path, as the API value: a badge such as
// Gi is appended when the form adds it on submit (badgeToApi).
func uiDefaults(node any, out map[string]string) {
	switch n := node.(type) {
	case []any:
		for _, v := range n {
			uiDefaults(v, out)
		}
	case map[string]any:
		path, _ := n["path"].(string)
		params, _ := n["fieldParams"].(map[string]any)
		if def, ok := params["defaultValue"]; ok && strings.HasPrefix(path, "spec.components.") {
			value := fmt.Sprint(def)
			if badge, _ := params["badge"].(string); badge != "" && params["badgeToApi"] == true {
				value += badge
			}
			out[path] = value
		}
		for _, v := range n {
			uiDefaults(v, out)
		}
	}
}

// uiRequired walks a uiSchema and collects the path of every field the form
// marks required, in any mode.
func uiRequired(node any, out map[string]bool) {
	switch n := node.(type) {
	case []any:
		for _, v := range n {
			uiRequired(v, out)
		}
	case map[string]any:
		path, _ := n["path"].(string)
		if validation, ok := n["validation"].(map[string]any); ok && path != "" {
			rules := []any{validation}
			if modes, ok := validation["modes"].(map[string]any); ok {
				for _, mode := range modes {
					rules = append(rules, mode)
				}
			}
			for _, rule := range rules {
				if r, ok := rule.(map[string]any); ok && r["required"] == true {
					out[path] = true
				}
			}
		}
		for _, v := range n {
			uiRequired(v, out)
		}
	}
}

// lookup returns the value at a dotted path of a decoded YAML document.
func lookup(doc map[string]any, path []string) (any, bool) {
	var cur any = doc
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[key]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// presetsFile is the part of the chart's values.yaml the presets live in.
type presetsFile struct {
	Presets []struct {
		Name    string         `json:"name"`
		Enabled bool           `json:"enabled"`
		Default bool           `json:"default"`
		Spec    map[string]any `json:"spec"`
	} `json:"presets"`
}

// defaultPreset returns the components of the topology's default preset in
// the chart's values.yaml, the enabled one that sets default.
func defaultPreset(t *testing.T, topology string) map[string]any {
	t.Helper()

	data, err := os.ReadFile(valuesPath)
	require.NoError(t, err)
	file := presetsFile{}
	require.NoError(t, yaml.Unmarshal(data, &file))

	var found []map[string]any
	for _, preset := range file.Presets {
		if !preset.Enabled || !preset.Default {
			continue
		}
		got, _ := lookup(preset.Spec, []string{"topology", "type"})
		require.NotEmpty(t, got, "default preset %s names its topology", preset.Name)
		if got == topology {
			found = append(found, preset.Spec)
		}
	}
	require.Len(t, found, 1, "default presets for %s", topology)
	components, ok := found[0]["components"].(map[string]any)
	require.True(t, ok, "the default preset for %s has components", topology)
	return components
}

// isCapacity reports whether a component field is capacity, which comes from
// the default preset and is never defaulted.
func isCapacity(field string) bool {
	return field == "resources" || field == "storage"
}

// TestDefaultSourcesAgree checks that every field has one default value (spec
// 015):
//   - shape: the Go fallback, the topology.yaml defaults: block, the uiSchema
//     defaultValue and the default preset agree;
//   - capacity: the defaults: block has none, the uiSchema pre-fills
//     equal the topology's default preset, and the uiSchema requires only
//     the engine storage size.
func TestDefaultSourcesAgree(t *testing.T) {
	t.Parallel()

	for _, topology := range []string{common.TopologyAsync, common.TopologyGroupReplication} {
		t.Run(topology, func(t *testing.T) {
			t.Parallel()

			data, err := os.ReadFile(filepath.Join(topologiesDir, topology, "topology.yaml"))
			require.NoError(t, err)
			file := topologyFile{}
			require.NoError(t, yaml.Unmarshal(data, &file))

			want := goDefaults(topology)
			blocks := map[string]map[string]any{}
			for name, comp := range file.Config.Components {
				blocks[name] = comp.Defaults
			}
			require.ElementsMatch(t, keys(want), keys(blocks), "components with a defaults: block")

			for name, goSpec := range want {
				for field := range blocks[name] {
					assert.False(t, isCapacity(field), "%s: the defaults: block sets %s, which is capacity", name, field)
				}
				raw, err := json.Marshal(blocks[name])
				require.NoError(t, err)
				block := corev1alpha1.ComponentSpec{}
				require.NoError(t, json.Unmarshal(raw, &block), name)

				wantJSON, err := json.Marshal(goSpec)
				require.NoError(t, err)
				gotJSON, err := json.Marshal(block)
				require.NoError(t, err)
				assert.JSONEq(t, string(wantJSON), string(gotJSON), "%s: Go fallback and defaults: block", name)
			}

			preset := defaultPreset(t, topology)
			for name, comp := range preset {
				fields, ok := comp.(map[string]any)
				require.True(t, ok, name)
				for field, value := range fields {
					if isCapacity(field) {
						continue
					}
					block, ok := blocks[name][field]
					if assert.True(t, ok, "the default preset sets %s.%s, which has no shape default", name, field) {
						assert.Equal(t, fmt.Sprint(block), fmt.Sprint(value), "%s.%s: defaults: block and default preset", name, field)
					}
				}
			}

			ui := map[string]string{}
			uiDefaults(file.UI, ui)
			require.NotEmpty(t, ui)
			for path, value := range ui {
				parts := strings.Split(strings.TrimPrefix(path, "spec.components."), ".")
				if len(parts) > 1 && parts[1] == "service" {
					// service is never defaulted by the provider; its
					// serviceType default is the CRD's static ClusterIP.
					continue
				}
				source, sourceName := blocks[parts[0]], "defaults: block"
				if len(parts) > 1 && isCapacity(parts[1]) {
					source, sourceName = nil, "default preset"
					if comp, ok := preset[parts[0]].(map[string]any); ok {
						source = comp
					}
				}
				got, ok := lookup(source, parts[1:])
				if assert.True(t, ok, "%s has a uiSchema default but none in the %s", path, sourceName) {
					assert.Equal(t, fmt.Sprint(got), value, "%s: %s and uiSchema", path, sourceName)
				}
			}

			// Absent resources mean no limits, so the form requires none of
			// their fields: a required one would keep it from editing such an
			// Instance. The engine storage size has no default, so it does.
			required := map[string]bool{}
			uiRequired(file.UI, required)
			assert.True(t, required["spec.components.engine.storage.size"], "the form requires the engine storage size")
			for path := range required {
				assert.NotContains(t, path, ".resources.", "%s may be absent, so the form must not require it", path)
			}
		})
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestDefaultTopologyAgrees checks that the default topology the provider
// declares for the CLI and the UI is the one Sync falls back to.
func TestDefaultTopologyAgrees(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../../definition/provider.yaml")
	require.NoError(t, err)
	file := struct {
		DefaultTopology string `json:"defaultTopology"`
	}{}
	require.NoError(t, yaml.Unmarshal(data, &file))

	assert.Equal(t, defaultTopology, file.DefaultTopology)
}
