package provider

import (
	"context"
	"os"
	"testing"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	monitoringv1alpha1 "github.com/openeverest/openeverest/v2/api/monitoring/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

func resources(cpu, memory string) corev1.ResourceRequirements {
	return requestsEqualLimits(cpu, memory)
}

func TestEngineDefaults(t *testing.T) {
	t.Parallel()

	t.Run("replicas", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, int32(3), engineReplicas(corev1alpha1.ComponentSpec{}))
		assert.Equal(t, int32(1), engineReplicas(corev1alpha1.ComponentSpec{Replicas: new(int32(1))}))
	})

	t.Run("resources", func(t *testing.T) {
		t.Parallel()
		set := resources("2", "8Gi")
		limitsOnly := corev1.ResourceRequirements{Limits: set.Limits}
		for _, tt := range []struct {
			name      string
			resources *corev1.ResourceRequirements
			want      corev1.ResourceRequirements
		}{
			{name: "absent gets the default", want: resources("1", "3Gi")},
			{name: "{} means none", resources: &corev1.ResourceRequirements{}, want: corev1.ResourceRequirements{}},
			{name: "set is kept", resources: &set, want: set},
			{name: "limits alone are not completed with default requests", resources: &limitsOnly, want: limitsOnly},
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

	set := resources("1", "1Gi")
	for _, tt := range []struct {
		name      string
		topology  string
		resources *corev1.ResourceRequirements
		want      corev1.ResourceRequirements
	}{
		{name: "absent on async gets HAProxy's size", topology: common.TopologyAsync, want: resources("200m", "200Mi")},
		{name: "absent on groupreplication gets Router's size", topology: common.TopologyGroupReplication, want: resources("200m", "256Mi")},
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

func TestValidateRouterMemory(t *testing.T) {
	t.Parallel()

	withMemory := func(memory string) *corev1.ResourceRequirements {
		return &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)}}
	}
	for _, tt := range []struct {
		name      string
		proxyType string
		resources *corev1.ResourceRequirements
		want      []string
	}{
		{name: "Router with the default", proxyType: common.ProxyTypeRouter},
		{name: "unset type is Router and gets the default", proxyType: ""},
		{name: "Router at the minimum", proxyType: common.ProxyTypeRouter, resources: withMemory("256Mi")},
		{name: "Router above the minimum", proxyType: common.ProxyTypeRouter, resources: withMemory("1Gi")},
		{name: "Router with no limits ({})", proxyType: common.ProxyTypeRouter, resources: &corev1.ResourceRequirements{}},
		{name: "Router below the minimum", proxyType: common.ProxyTypeRouter, resources: withMemory("200Mi"), want: []string{"spec.components[proxy].resources.limits.memory"}},
		{name: "unset type below the minimum", proxyType: "", resources: withMemory("128Mi"), want: []string{"spec.components[proxy].resources.limits.memory"}},
		{name: "HAProxy below Router's minimum", proxyType: common.ProxyTypeHAProxy, resources: withMemory("200Mi")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: tt.proxyType, Resources: tt.resources},
			})
			var got []string
			for _, err := range validateProxy(inst) {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("a default below the minimum asks for resources", func(t *testing.T) {
		t.Parallel()
		errs := validateRouterMemory(corev1alpha1.ComponentSpec{Type: common.ProxyTypeRouter}, common.TopologyAsync, field.NewPath("spec", "components").Key(common.ComponentProxy))
		require.Len(t, errs, 1)
		assert.Equal(t, "spec.components[proxy].resources", errs[0].Field)
		assert.Contains(t, errs[0].Detail, "256Mi")
	})
}

func TestValidateEngine(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		replicas *int32
		want     []string
	}{
		{name: "unset is allowed: Sync defaults it"},
		{name: "one is allowed", replicas: new(int32(1))},
		{name: "zero is rejected", replicas: new(int32(0)), want: []string{"spec.components[engine].replicas"}},
		{name: "negative is rejected", replicas: new(int32(-1)), want: []string{"spec.components[engine].replicas"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {Replicas: tt.replicas},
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

// TestSyncMinimalInstance checks the values a minimal Instance gets on each
// topology: the GA values of spec 015 §4.13.
func TestSyncMinimalInstance(t *testing.T) {
	t.Parallel()

	t.Run("groupreplication is the default topology", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, "", map[string]corev1alpha1.ComponentSpec{common.ComponentEngine: {}})
		assert.Equal(t, psv1.ClusterTypeGR, cluster.Spec.MySQL.ClusterType)
	})

	t.Run("groupreplication", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine: {},
			common.ComponentProxy:  {},
		})

		assert.Equal(t, psv1.ClusterTypeGR, cluster.Spec.MySQL.ClusterType)
		assert.Equal(t, int32(3), cluster.Spec.MySQL.Size)
		assert.Equal(t, resources("1", "3Gi"), cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))

		require.NotNil(t, cluster.Spec.Proxy.Router)
		assert.True(t, cluster.Spec.Proxy.Router.Enabled)
		assert.False(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.Router.Size)
		assert.Equal(t, resources("200m", "256Mi"), cluster.Spec.Proxy.Router.Resources)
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
		assert.Equal(t, resources("200m", "256Mi"), cluster.Spec.Proxy.HAProxy.Resources)
	})

	t.Run("async", func(t *testing.T) {
		t.Parallel()
		cluster := syncCluster(t, common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentEngine:       {},
			common.ComponentOrchestrator: {},
			common.ComponentProxy:        {},
		})

		assert.Equal(t, psv1.ClusterTypeAsync, cluster.Spec.MySQL.ClusterType)
		assert.Equal(t, int32(3), cluster.Spec.MySQL.Size)
		assert.Equal(t, resources("1", "3Gi"), cluster.Spec.MySQL.Resources)
		assert.Equal(t, "25Gi", volumeSize(t, cluster))

		assert.True(t, cluster.Spec.Orchestrator.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Orchestrator.Size)

		require.NotNil(t, cluster.Spec.Proxy.HAProxy)
		assert.True(t, cluster.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cluster.Spec.Proxy.Router.Enabled)
		assert.Equal(t, int32(3), cluster.Spec.Proxy.HAProxy.Size)
		assert.Equal(t, resources("200m", "200Mi"), cluster.Spec.Proxy.HAProxy.Resources)
	})
}

// TestSyncEmptyGroups checks what {} means for each core-typed group:
// resources {} is "none", storage {} gets the default size, and
// schedulingPolicy {} is the same as leaving it out.
func TestSyncEmptyGroups(t *testing.T) {
	t.Parallel()

	for _, topology := range []string{common.TopologyAsync, common.TopologyGroupReplication} {
		t.Run(topology, func(t *testing.T) {
			t.Parallel()

			bare := map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {},
				common.ComponentProxy:  {},
			}
			empty := map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {
					Resources:        &corev1.ResourceRequirements{},
					Storage:          &corev1alpha1.Storage{},
					SchedulingPolicy: &commonv1alpha1.SchedulingPolicy{},
				},
				common.ComponentProxy: {
					Resources:        &corev1.ResourceRequirements{},
					SchedulingPolicy: &commonv1alpha1.SchedulingPolicy{},
				},
			}
			if topology == common.TopologyAsync {
				bare[common.ComponentOrchestrator] = corev1alpha1.ComponentSpec{}
				empty[common.ComponentOrchestrator] = corev1alpha1.ComponentSpec{
					Resources:        &corev1.ResourceRequirements{},
					SchedulingPolicy: &commonv1alpha1.SchedulingPolicy{},
				}
			}

			want := syncCluster(t, topology, bare)
			got := syncCluster(t, topology, empty)

			assert.Equal(t, corev1.ResourceRequirements{}, got.Spec.MySQL.Resources, "engine resources {} means none")
			assert.Equal(t, "25Gi", volumeSize(t, got), "engine storage {} gets the default size")
			proxy, wantProxy := got.Spec.Proxy.Router.PodSpec, want.Spec.Proxy.Router.PodSpec
			if topology == common.TopologyAsync {
				proxy, wantProxy = got.Spec.Proxy.HAProxy.PodSpec, want.Spec.Proxy.HAProxy.PodSpec
			}
			assert.Equal(t, corev1.ResourceRequirements{}, proxy.Resources, "proxy resources {} means none")

			// Apart from resources, {} renders exactly like absence.
			got.Spec.MySQL.Resources = want.Spec.MySQL.Resources
			proxy.Resources = wantProxy.Resources
			if topology == common.TopologyAsync {
				got.Spec.Proxy.HAProxy.PodSpec = proxy
			} else {
				got.Spec.Proxy.Router.PodSpec = proxy
			}
			assert.Equal(t, want.Spec, got.Spec)
		})
	}
}
