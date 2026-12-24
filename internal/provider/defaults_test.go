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

const topologiesDir = "../../definition/topologies"

func TestEngineDefaults(t *testing.T) {
	t.Parallel()

	t.Run("replicas", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, int32(3), replicasOr(corev1alpha1.ComponentSpec{}, defaultEngineReplicas))
		assert.Equal(t, int32(1), replicasOr(corev1alpha1.ComponentSpec{Replicas: new(int32(1))}, defaultEngineReplicas))
	})

	t.Run("resources", func(t *testing.T) {
		t.Parallel()
		set := limits("2", "8Gi")
		limitsAndRequests := corev1.ResourceRequirements{Limits: set.Limits, Requests: limits("1", "4Gi").Limits}
		for _, tt := range []struct {
			name      string
			resources *corev1.ResourceRequirements
			want      corev1.ResourceRequirements
		}{
			{name: "absent gets the default limits, no requests", want: limits("1", "3Gi")},
			{name: "{} means none", resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
			{name: "set is kept", resources: &set, want: set},
			{name: "requests are kept as set", resources: &limitsAndRequests, want: limitsAndRequests},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, tt.want, engineResources(corev1alpha1.ComponentSpec{Resources: tt.resources}))
			})
		}
	})

	t.Run("storage size", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name    string
			storage *corev1alpha1.Storage
			want    string
		}{
			{name: "absent gets the default", want: "25Gi"},
			{name: "{} gets the default size", storage: &corev1alpha1.Storage{}, want: "25Gi"},
			{name: "storage class alone gets the default size", storage: &corev1alpha1.Storage{StorageClass: new("fast")}, want: "25Gi"},
			{name: "set is kept", storage: &corev1alpha1.Storage{Size: resource.MustParse("100Gi")}, want: "100Gi"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				got := engineStorageSize(corev1alpha1.ComponentSpec{Storage: tt.storage})
				assert.Equal(t, tt.want, got.String())
			})
		}
	})
}

func TestProxyResources(t *testing.T) {
	t.Parallel()

	set := limits("1", "1Gi")
	for _, tt := range []struct {
		name      string
		topology  string
		resources *corev1.ResourceRequirements
		want      corev1.ResourceRequirements
	}{
		{name: "absent on async gets HAProxy's size", topology: common.TopologyAsync, want: limits("200m", "200Mi")},
		{name: "absent on groupreplication gets Router's size", topology: common.TopologyGroupReplication, want: limits("200m", "256Mi")},
		{name: "{} means none on async", topology: common.TopologyAsync, resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
		{name: "{} means none on groupreplication", topology: common.TopologyGroupReplication, resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
		{name: "set is kept", topology: common.TopologyGroupReplication, resources: &set, want: set},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, proxyResources(corev1alpha1.ComponentSpec{Resources: tt.resources}, tt.topology))
		})
	}
}

func TestValidateEngine(t *testing.T) {
	t.Parallel()

	withLimits := func(cpu, memory string) *corev1.ResourceRequirements {
		r := limits(cpu, memory)
		return &r
	}
	for _, tt := range []struct {
		name      string
		replicas  *int32
		resources *corev1.ResourceRequirements
		want      []string
	}{
		{name: "unset is allowed: Sync defaults it"},
		{name: "one replica is allowed", replicas: new(int32(1))},
		{name: "zero replicas are rejected", replicas: new(int32(0)), want: []string{"spec.components[engine].replicas"}},
		{name: "negative replicas are rejected", replicas: new(int32(-1)), want: []string{"spec.components[engine].replicas"}},
		{name: "{} resources mean none", resources: &corev1.ResourceRequirements{}},
		{name: "a memory limit alone is enough", resources: withLimits("", "2Gi")},
		{name: "a CPU limit alone needs a memory limit", resources: withLimits("1", ""), want: []string{"spec.components[engine].resources.limits.memory"}},
		{
			name:      "requests alone need a memory limit",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}},
			want:      []string{"spec.components[engine].resources.limits.memory"},
		},
		{
			name: "a request above its limit is rejected",
			resources: &corev1.ResourceRequirements{
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("2Gi")},
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
			},
			want: []string{"spec.components[engine].resources.requests.cpu"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {Replicas: tt.replicas, Resources: tt.resources},
			})
			var got []string
			for _, err := range validateEngine(inst) {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got)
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

// TestSyncMinimalInstance checks what a minimal Instance, engine: {} alone,
// gets on each topology: the GA values of spec 015 §4.13, with the proxy and,
// on async, the orchestrator deployed with their defaults.
func TestSyncMinimalInstance(t *testing.T) {
	t.Parallel()

	minimal := func() map[string]corev1alpha1.ComponentSpec {
		return map[string]corev1alpha1.ComponentSpec{common.ComponentEngine: {}}
	}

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
		assert.Equal(t, limits("1", "3Gi"), cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))
		assert.Equal(t, preferredAntiAffinity(podComponentEngine), cluster.Spec.MySQL.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Proxy)
		require.NotNil(t, cluster.Spec.Proxy.Router)
		assert.True(t, cluster.Spec.Proxy.Router.Enabled)
		assert.False(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.Router.Size)
		assert.Equal(t, limits("200m", "256Mi"), cluster.Spec.Proxy.Router.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentProxy), cluster.Spec.Proxy.Router.Affinity)
	})

	t.Run("haproxy on groupreplication gets the topology's resources", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine: {},
			common.ComponentProxy:  {Type: common.ProxyTypeHAProxy},
		})

		require.NotNil(t, cluster.Spec.Proxy.HAProxy)
		assert.True(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.HAProxy.Size)
		assert.Equal(t, limits("200m", "256Mi"), cluster.Spec.Proxy.HAProxy.Resources)
	})

	t.Run("async", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyAsync, minimal())

		assert.Equal(t, psv1.ClusterTypeAsync, cluster.Spec.MySQL.ClusterType)
		assert.Equal(t, int32(3), cluster.Spec.MySQL.Size)
		assert.Equal(t, limits("1", "3Gi"), cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))
		assert.Equal(t, preferredAntiAffinity(podComponentEngine), cluster.Spec.MySQL.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Orchestrator)
		assert.True(t, cluster.Spec.Orchestrator.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Orchestrator.Size)
		assert.Equal(t, limits("", "512Mi"), cluster.Spec.Orchestrator.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentOrchestrator), cluster.Spec.Orchestrator.Affinity)

		assert.False(t, cluster.Spec.Unsafe.Proxy)
		require.NotNil(t, cluster.Spec.Proxy.HAProxy)
		assert.True(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cluster.Spec.Proxy.Router.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.HAProxy.Size)
		assert.Equal(t, limits("200m", "200Mi"), cluster.Spec.Proxy.HAProxy.Resources)
		assert.Equal(t, preferredAntiAffinity(podComponentProxy), cluster.Spec.Proxy.HAProxy.Affinity)
	})

	t.Run("an absent component is the same as {}", func(t *testing.T) {
		t.Parallel()
		for _, topology := range []string{common.TopologyAsync, common.TopologyGroupReplication} {
			every := map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {},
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
			common.ComponentEngine:       {},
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

// TestSyncEmptyGroups checks what {} means for each core-typed group, all of
// which are defaultable: resources {} and schedulingPolicy {} mean none, and
// storage {} gets the default size.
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
			engine.Storage = &corev1alpha1.Storage{}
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
			assert.Equal(t, "25Gi", volumeSize(t, got), "engine storage {} gets the default size")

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

// goDefaults returns, per component, the defaults Sync uses on a topology,
// written as the partial ComponentSpec a defaults: block holds.
func goDefaults(topology string) map[string]corev1alpha1.ComponentSpec {
	out := map[string]corev1alpha1.ComponentSpec{
		common.ComponentEngine: {
			Replicas:         new(defaultEngineReplicas),
			Resources:        new(defaultEngineResources),
			Storage:          &corev1alpha1.Storage{Size: defaultEngineStorageSize},
			SchedulingPolicy: defaultSchedulingPolicy(podComponentEngine),
		},
		common.ComponentProxy: {
			Type:             defaultProxyType(topology),
			Replicas:         new(defaultProxyReplicas),
			Resources:        new(proxyResources(corev1alpha1.ComponentSpec{}, topology)),
			SchedulingPolicy: defaultSchedulingPolicy(podComponentProxy),
		},
	}
	if topology == common.TopologyAsync {
		out[common.ComponentOrchestrator] = corev1alpha1.ComponentSpec{
			Replicas:         new(defaultOrchestratorReplicas),
			Resources:        new(defaultOrchestratorResources),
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

// TestDefaultSourcesAgree checks that every field has one default value: the
// Go fallback, the topology.yaml defaults: block and the uiSchema
// defaultValue agree on every topology (spec 015 §4.13).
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

			fields := map[string]string{}
			uiDefaults(file.UI, fields)
			require.NotEmpty(t, fields)
			for path, value := range fields {
				parts := strings.Split(strings.TrimPrefix(path, "spec.components."), ".")
				if len(parts) > 1 && parts[1] == "service" {
					// service is never defaulted by the provider; its
					// serviceType default is the CRD's static ClusterIP.
					continue
				}
				block, ok := lookup(blocks[parts[0]], parts[1:])
				if assert.True(t, ok, "%s has a uiSchema default but none in the defaults: block", path) {
					assert.Equal(t, fmt.Sprint(block), value, "%s: defaults: block and uiSchema", path)
				}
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
