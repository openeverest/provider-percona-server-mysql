package provider

import (
	"fmt"
	"strconv"
	"strings"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// The operator's names for the MySQL data volumes (pkg/mysql): the
// StatefulSet <cluster>-mysql claims datadir-<cluster>-mysql-<ordinal>,
// labelled with the cluster's MatchLabels for app "mysql".
const (
	mysqlAppName        = "mysql"
	mysqlDataVolumeName = "datadir"
)

// withEngineStorageSize adds to status the size the engine's volumes have:
// the smallest across the MySQL data volumes of the pods the cluster runs,
// as the volumes report it. The runtime publishes it as
// status.components[engine].storage.size, which clients pre-fill a missing
// size from and check that a new size does not shrink the volumes against.
// Nothing is added while no volume reports a size.
//
// The claims are listed with an uncached read, so the provider needs only
// list on persistentvolumeclaims and starts no informer for them. The
// operator annotates the cluster while it resizes the volumes and removes
// the annotation when it is done, so the owned-object watch calls Status
// again once the volumes have their new size.
func withEngineStorageSize(c *controller.Context, cluster *psv1.PerconaServerMySQL, status controller.Status) (controller.Status, error) {
	claims, err := mysqlDataVolumes(c, cluster)
	if err != nil {
		return controller.Status{}, err
	}
	if size, ok := controller.ProvisionedStorageSize(claims); ok {
		status = status.WithStorageSize(common.ComponentEngine, size)
	}
	return status, nil
}

// mysqlDataVolumes returns the MySQL data volumes of the pods the cluster
// runs: those of a lower ordinal than its size, the ones the operator
// resizes. Volumes a scale-down left behind are not counted.
func mysqlDataVolumes(c *controller.Context, cluster *psv1.PerconaServerMySQL) ([]corev1.PersistentVolumeClaim, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("PersistentVolumeClaimList"))
	if err := c.List(list, client.MatchingLabels(cluster.Labels(mysqlAppName, "database"))); err != nil {
		return nil, fmt.Errorf("list MySQL volumes of PerconaServerMySQL %q: %w", cluster.Name, err)
	}

	prefix := mysqlDataVolumeName + "-" + cluster.Name + "-" + mysqlAppName + "-"
	var claims []corev1.PersistentVolumeClaim
	for i := range list.Items {
		suffix, ok := strings.CutPrefix(list.Items[i].GetName(), prefix)
		if !ok {
			continue
		}
		ordinal, err := strconv.Atoi(suffix)
		if err != nil || ordinal < 0 || strconv.Itoa(ordinal) != suffix || ordinal >= int(cluster.Spec.MySQL.Size) {
			continue
		}
		claim := corev1.PersistentVolumeClaim{}
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &claim); err != nil {
			return nil, fmt.Errorf("decode PersistentVolumeClaim %q: %w", list.Items[i].GetName(), err)
		}
		claims = append(claims, claim)
	}
	return claims, nil
}
