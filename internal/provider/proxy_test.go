package provider

import (
	"encoding/json"
	"testing"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

func proxyWithConfiguration(t *testing.T, configuration string) *runtime.RawExtension {
	t.Helper()

	raw, err := json.Marshal(map[string]any{"configuration": configuration})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}
	return &runtime.RawExtension{Raw: raw}
}

func TestValidateProxy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		inst         *corev1alpha1.Instance
		want         []string
		wantWarnings []string
	}{
		{
			name: "absent is ok: it is deployed with its defaults",
			inst: instanceWithTopology(common.TopologyAsync, nil),
		},
		{
			name: "haproxy on async",
			inst: instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeHAProxy, Replicas: ptr32(2)},
			}),
		},
		{
			name: "empty type on async defaults to haproxy",
			inst: instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {},
			}),
		},
		{
			name: "router on async rejected",
			inst: instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeRouter},
			}),
			want: []string{"spec.components[proxy].type"},
		},
		{
			name: "router on group-replication",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeRouter, Replicas: ptr32(2)},
			}),
		},
		{
			name: "haproxy on group-replication",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeHAProxy},
			}),
		},
		{
			name: "router size 1 on group-replication is not rejected (unsafe flag handles it)",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeRouter, Replicas: ptr32(1)},
			}),
		},
		{
			name: "proxy size 0 opts out with a warning",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeRouter, Replicas: ptr32(0)},
			}),
			wantWarnings: []string{proxyOptOutWarning},
		},
		{
			name: "negative proxy size rejected",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Replicas: ptr32(-1)},
			}),
			want: []string{"spec.components[proxy].replicas"},
		},
		{
			name: "Router below Percona's sample memory is allowed",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: common.ProxyTypeRouter, Resources: &corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
				}},
			}),
		},
		{
			name: "proxy without a memory limit is allowed",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Resources: &corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
				}},
			}),
		},
		{
			name: "proxy request above limit rejected",
			inst: instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Resources: &corev1.ResourceRequirements{
					Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m")},
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1")},
				}},
			}),
			want: []string{"spec.components[proxy].resources.requests.cpu"},
		},
		{
			name: "unknown type rejected",
			inst: instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
				common.ComponentProxy: {Type: "proxysql"},
			}),
			want: []string{"spec.components[proxy].type"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			errs, warnings := validateProxy(tt.inst)
			var got []string
			for _, err := range errs {
				got = append(got, err.Field)
			}
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantWarnings, warnings)
		})
	}
}

func TestApplyProxy(t *testing.T) {
	t.Parallel()

	spec := &corev1alpha1.ProviderSpec{
		Components: map[string]corev1alpha1.Component{
			common.ComponentProxy: {Type: common.ProxyTypeHAProxy},
		},
		ComponentTypes: map[string]corev1alpha1.ComponentType{
			common.ProxyTypeHAProxy: {
				DefaultVersion: "2.8.18-1",
				Versions: []corev1alpha1.ComponentVersion{
					{Version: "2.8.18-1", Image: "percona/haproxy:2.8.18-1"},
				},
			},
			common.ProxyTypeRouter: {
				DefaultVersion: "8.4.10",
				Versions: []corev1alpha1.ComponentVersion{
					{Version: "8.4.10", Image: "percona/percona-mysql-router:8.4.10"},
				},
			},
		},
	}

	t.Run("absent on async is deployed with its defaults", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyAsync, nil)
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		assert.True(t, cr.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cr.Spec.Proxy.Router.Enabled)
		assert.False(t, cr.Spec.Unsafe.Proxy)
		assert.Equal(t, defaultProxyReplicas, cr.Spec.Proxy.HAProxy.Size)
		assert.Empty(t, cr.Spec.Proxy.HAProxy.Resources, "capacity is never defaulted")
		assert.Equal(t, defaultSchedulingPolicy(podComponentProxy).Affinity, cr.Spec.Proxy.HAProxy.Affinity.Advanced)
	})

	t.Run("absent on group-replication is a Router with its defaults", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyGroupReplication, nil)
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		assert.True(t, cr.Spec.Proxy.Router.Enabled)
		assert.False(t, cr.Spec.Proxy.HAProxy.Enabled)
		assert.False(t, cr.Spec.Unsafe.Proxy)
		assert.Empty(t, cr.Spec.Proxy.Router.Resources, "capacity is never defaulted")
	})

	t.Run("replicas 0 opts out and sets unsafe flag", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {Replicas: ptr32(0)},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if cr.Spec.Proxy.HAProxy.Enabled || cr.Spec.Proxy.Router.Enabled {
			t.Fatal("expected proxy disabled")
		}
		if !cr.Spec.Unsafe.Proxy {
			t.Fatal("expected unsafeFlags.proxy")
		}
	})

	t.Run("haproxy on async", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {
				Type:     common.ProxyTypeHAProxy,
				Replicas: ptr32(3),
				Service:  &corev1alpha1.Service{ServiceType: corev1.ServiceTypeLoadBalancer},
			},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if !cr.Spec.Proxy.HAProxy.Enabled {
			t.Fatal("haproxy should be enabled")
		}
		if cr.Spec.Proxy.Router.Enabled {
			t.Fatal("router must be off when haproxy is on")
		}
		if cr.Spec.Proxy.HAProxy.Size != 3 {
			t.Fatalf("size: got %d", cr.Spec.Proxy.HAProxy.Size)
		}
		if cr.Spec.Proxy.HAProxy.Image != "percona/haproxy:2.8.18-1" {
			t.Fatalf("image: got %q", cr.Spec.Proxy.HAProxy.Image)
		}
		if cr.Spec.Proxy.HAProxy.Expose.Type != corev1.ServiceTypeLoadBalancer {
			t.Fatalf("expose: got %q", cr.Spec.Proxy.HAProxy.Expose.Type)
		}
		if cr.Spec.Unsafe.Proxy {
			t.Fatal("unsafe flag should be cleared")
		}
	})

	t.Run("router on group-replication", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {Type: common.ProxyTypeRouter},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if !cr.Spec.Proxy.Router.Enabled {
			t.Fatal("router should be enabled")
		}
		if cr.Spec.Proxy.HAProxy.Enabled {
			t.Fatal("haproxy must be off when router is on")
		}
		if cr.Spec.Proxy.Router.Size != defaultProxyReplicas {
			t.Fatalf("size: got %d", cr.Spec.Proxy.Router.Size)
		}
		if cr.Spec.Proxy.Router.Image != "percona/percona-mysql-router:8.4.10" {
			t.Fatalf("image: got %q", cr.Spec.Proxy.Router.Image)
		}
	})

	t.Run("empty type on group-replication defaults to router", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if !cr.Spec.Proxy.Router.Enabled || cr.Spec.Proxy.HAProxy.Enabled {
			t.Fatal("expected router default on group-replication")
		}
	})

	t.Run("haproxy configuration is passed through verbatim", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {
				Type:       common.ProxyTypeHAProxy,
				Parameters: proxyWithConfiguration(t, "timeout client 30s\n"),
			},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if cr.Spec.Proxy.HAProxy.Configuration != "timeout client 30s\n" {
			t.Fatalf("configuration = %q", cr.Spec.Proxy.HAProxy.Configuration)
		}
	})

	t.Run("router configuration is passed through verbatim", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyGroupReplication, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {
				Type:       common.ProxyTypeRouter,
				Parameters: proxyWithConfiguration(t, "[DEFAULT]\nmax_total_connections=512\n"),
			},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if cr.Spec.Proxy.Router.Configuration != "[DEFAULT]\nmax_total_connections=512\n" {
			t.Fatalf("configuration = %q", cr.Spec.Proxy.Router.Configuration)
		}
	})

	t.Run("no parameters leaves configuration empty", func(t *testing.T) {
		t.Parallel()
		cr := &psv1.PerconaServerMySQL{}
		inst := instanceWithTopology(common.TopologyAsync, map[string]corev1alpha1.ComponentSpec{
			common.ComponentProxy: {Type: common.ProxyTypeHAProxy},
		})
		if err := applyProxy(cr, inst, spec); err != nil {
			t.Fatal(err)
		}
		if cr.Spec.Proxy.HAProxy.Configuration != "" {
			t.Fatalf("configuration = %q, want empty", cr.Spec.Proxy.HAProxy.Configuration)
		}
	})
}
