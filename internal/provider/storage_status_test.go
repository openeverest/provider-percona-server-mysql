package provider

import (
	"context"
	"testing"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// dataVolume returns a claim of the cluster "db" named name, labelled as the
// operator labels the MySQL data volumes, that requests requested and, when
// capacity is set, has a volume of that size.
func dataVolume(name, requested, capacity string) *corev1.PersistentVolumeClaim {
	cluster := &psv1.PerconaServerMySQL{ObjectMeta: metav1.ObjectMeta{Name: "db"}}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "team-a",
			Labels:    cluster.Labels(mysqlAppName, "database"),
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(requested)},
			},
		},
	}
	if capacity != "" {
		pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(capacity)}
	}
	return pvc
}

// statusOf runs Status for an Instance "db" whose PerconaServerMySQL runs
// mysqlSize MySQL pods in state, with objs in the cluster.
func statusOf(t *testing.T, state psv1.StatefulAppState, mysqlSize int32, objs ...client.Object) controller.Status {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, corev1alpha1.AddToScheme(scheme))
	require.NoError(t, backupv1alpha1.AddToScheme(scheme))
	require.NoError(t, psv1.AddToScheme(scheme))

	in := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "team-a", UID: "instance-uid"},
		Spec: corev1alpha1.InstanceSpec{
			ProviderRef: commonv1alpha1.ObjectRef{Name: common.ProviderName},
			Components: map[string]corev1alpha1.ComponentSpec{
				common.ComponentEngine: {Storage: &corev1alpha1.Storage{Size: resource.MustParse("25Gi")}},
			},
		},
	}
	cluster := &psv1.PerconaServerMySQL{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "team-a"},
		Status:     psv1.PerconaServerMySQLStatus{State: state},
	}
	cluster.Spec.MySQL.Size = mysqlSize

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, in, cluster)...).Build()
	c := controller.NewContext(context.Background(), cl, in, common.ProviderName)
	status, err := New().Status(c)
	require.NoError(t, err)
	return status
}

func TestStatusStorageSize(t *testing.T) {
	t.Parallel()

	t.Run("reports the smallest volume of the pods the cluster runs", func(t *testing.T) {
		t.Parallel()

		status := statusOf(t, psv1.StateInitializing, 3,
			dataVolume("datadir-db-mysql-0", "50Gi", "50Gi"),
			dataVolume("datadir-db-mysql-1", "50Gi", "25Gi"),
			dataVolume("datadir-db-mysql-2", "50Gi", "50Gi"),
		)

		require.Len(t, status.StorageSizes, 1)
		assert.Equal(t, common.ComponentEngine, status.StorageSizes[0].Component)
		assert.Equal(t, "25Gi", status.StorageSizes[0].Size.String(), "a resize reads as the old size until every volume has grown")
	})

	t.Run("counts a claim with no volume yet at the size it requests", func(t *testing.T) {
		t.Parallel()

		status := statusOf(t, psv1.StateInitializing, 1, dataVolume("datadir-db-mysql-0", "25Gi", ""))

		require.Len(t, status.StorageSizes, 1)
		assert.Equal(t, "25Gi", status.StorageSizes[0].Size.String())
	})

	t.Run("leaves out volumes of other clusters and of pods a scale-down removed", func(t *testing.T) {
		t.Parallel()

		other := dataVolume("datadir-db2-mysql-0", "1Gi", "1Gi")
		other.Labels["app.kubernetes.io/instance"] = "db2"
		status := statusOf(t, psv1.StateInitializing, 1,
			dataVolume("datadir-db-mysql-0", "25Gi", "25Gi"),
			dataVolume("datadir-db-mysql-1", "10Gi", "10Gi"),
			dataVolume("datadir-db-mysql-01", "10Gi", "10Gi"),
			dataVolume("unrelated-db-mysql-0", "10Gi", "10Gi"),
			other,
		)

		require.Len(t, status.StorageSizes, 1)
		assert.Equal(t, "25Gi", status.StorageSizes[0].Size.String())
	})

	t.Run("leaves out claims without the operator's labels", func(t *testing.T) {
		t.Parallel()

		claim := dataVolume("datadir-db-mysql-0", "25Gi", "25Gi")
		claim.Labels["app.kubernetes.io/instance"] = "db2"

		assert.Empty(t, statusOf(t, psv1.StateInitializing, 1, claim).StorageSizes)
	})

	t.Run("reports nothing before the volumes exist", func(t *testing.T) {
		t.Parallel()

		assert.Empty(t, statusOf(t, psv1.StateInitializing, 3).StorageSizes)
	})

	t.Run("reports the size in every state", func(t *testing.T) {
		t.Parallel()

		for _, state := range []psv1.StatefulAppState{psv1.StateError, psv1.StatePaused, psv1.StateInitializing, ""} {
			status := statusOf(t, state, 1, dataVolume("datadir-db-mysql-0", "25Gi", "25Gi"))
			require.Len(t, status.StorageSizes, 1, "state %q", state)
			assert.Equal(t, "25Gi", status.StorageSizes[0].Size.String(), "state %q", state)
		}
	})
}
