package provider

import (
	"testing"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
)

func TestApplyEngineExpose(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		service *oecorev1.Service
		want    psv1.ServiceExposeTogglable
	}{
		{
			name: "no service disables both primary and per-pod exposure",
			want: psv1.ServiceExposeTogglable{},
		},
		{
			name:    "ClusterIP enables both with the default type",
			service: &oecorev1.Service{Type: corev1.ServiceTypeClusterIP},
			want: psv1.ServiceExposeTogglable{
				Enabled:       true,
				ServiceExpose: psv1.ServiceExpose{Type: corev1.ServiceTypeClusterIP},
			},
		},
		{
			name: "LoadBalancer with annotations and source ranges",
			service: &oecorev1.Service{
				Type:                     corev1.ServiceTypeLoadBalancer,
				Annotations:              map[string]string{"a": "b"},
				LoadBalancerSourceRanges: oecorev1.SourceRanges{"10.0.0.0/8"},
			},
			want: psv1.ServiceExposeTogglable{
				Enabled: true,
				ServiceExpose: psv1.ServiceExpose{
					Type:                     corev1.ServiceTypeLoadBalancer,
					Annotations:              map[string]string{"a": "b"},
					LoadBalancerSourceRanges: []string{"10.0.0.0/8"},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cluster := &psv1.PerconaServerMySQL{}
			applyEngineExpose(cluster, oecorev1.ComponentSpec{Service: tt.service})

			assert.Equal(t, tt.want, cluster.Spec.MySQL.ExposePrimary)
			assert.Equal(t, tt.want, cluster.Spec.MySQL.Expose)
		})
	}
}

func TestServiceExposeSourceRanges(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		serviceType corev1.ServiceType
		wantRanges  []string
	}{
		{name: "LoadBalancer", serviceType: corev1.ServiceTypeLoadBalancer, wantRanges: []string{"10.0.0.0/8", "192.168.1.100/32"}},
		{name: "ClusterIP", serviceType: corev1.ServiceTypeClusterIP},
		{name: "NodePort", serviceType: corev1.ServiceTypeNodePort},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			expose := serviceExposeFromComponent(&oecorev1.Service{
				Type:                     tt.serviceType,
				Annotations:              map[string]string{"a": "b"},
				LoadBalancerSourceRanges: oecorev1.SourceRanges{"10.0.0.0/8", "192.168.1.100"},
			})
			assert.Equal(t, tt.serviceType, expose.Type)
			assert.Equal(t, map[string]string{"a": "b"}, expose.Annotations)
			assert.Equal(t, tt.wantRanges, expose.LoadBalancerSourceRanges)
		})
	}
}
