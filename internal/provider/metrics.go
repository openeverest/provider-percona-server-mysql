package provider

import (
	"fmt"
	"slices"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-percona-server-mysql/internal/common"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
)

const (
	// monitorUser is the operator-managed MySQL user with the read-only
	// grants exporters need.
	monitorUser = string(psv1.UserMonitor)

	mysqldExporterContainerName = "mysqld-exporter"
	mysqldExporterPort          = 9104
	metricsPortName             = "metrics"
	metricsPath                 = "/metrics"
)

// applyMetricsExporter adds a mysqld_exporter sidecar to every engine pod
// while a class bound to the Instance requires metrics. While that is
// unresolved the sidecar stays as live, so the pods do not roll twice.
func applyMetricsExporter(c *controller.Context, cluster, live *psv1.PerconaServerMySQL, required controller.Requirement, providerSpec *corev1alpha1.ProviderSpec) error {
	if !required.Else(hasMetricsExporter(live)) {
		return nil
	}

	image := defaultImageForComponentType(providerSpec, common.ComponentTypeMySQLDExporter)
	if image == "" {
		return fmt.Errorf("cannot resolve image for component type %q", common.ComponentTypeMySQLDExporter)
	}

	// image floats with the provider's own version catalog rather than an
	// Instance field the owner controls, so a provider upgrade that bumps it
	// must go through maintenance approval instead of rolling the pods on
	// its own (see gatedSidecarImage). existingMetricsExporterImage(live) is
	// "" for a cluster that doesn't exist yet or doesn't run the exporter
	// yet, so a cluster newly adding it applies directly: there is nothing
	// running to disrupt.
	image = gatedSidecarImage(c, engineRestartSeverity(live), "mysqld_exporter", existingMetricsExporterImage(live), image)

	cluster.Spec.MySQL.Sidecars = append(cluster.Spec.MySQL.Sidecars, mysqldExporterContainer(image, cluster.Spec.SecretsName, requiresSecureTransport(cluster)))
	return nil
}

// existingMetricsExporterImage returns the image of the mysqld_exporter
// sidecar on the live cluster's MySQL pods, "" when the cluster or the
// sidecar doesn't exist yet.
func existingMetricsExporterImage(live *psv1.PerconaServerMySQL) string {
	if live == nil {
		return ""
	}
	return existingContainerImage(live.Spec.MySQL.Sidecars, mysqldExporterContainerName)
}

// mysqldExporterContainer is the exporter sidecar. When the engine requires
// TLS, it connects with TLS too, without verifying the certificate: it only
// connects over the loopback interface.
func mysqldExporterContainer(image, usersSecretName string, requireTLS bool) corev1.Container {
	args := []string{
		"--mysqld.address=127.0.0.1:3306",
		"--mysqld.username=" + monitorUser,
	}
	if requireTLS {
		args = append(args, "--tls.insecure-skip-verify")
	}
	return corev1.Container{
		Name:            mysqldExporterContainerName,
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args:            args,
		Env: []corev1.EnvVar{{
			Name: "MYSQLD_EXPORTER_PASSWORD",
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: usersSecretName},
					Key:                  monitorUser,
				},
			},
		}},
		Ports: []corev1.ContainerPort{{
			Name:          metricsPortName,
			ContainerPort: mysqldExporterPort,
			Protocol:      corev1.ProtocolTCP,
		}},
	}
}

// hasMetricsExporter reports whether the engine CR, nil before it exists,
// carries the exporter sidecar.
func hasMetricsExporter(cluster *psv1.PerconaServerMySQL) bool {
	if cluster == nil {
		return false
	}
	return slices.ContainsFunc(cluster.Spec.MySQL.Sidecars, func(c corev1.Container) bool {
		return c.Name == mysqldExporterContainerName
	})
}

func defaultImageForComponentType(spec *corev1alpha1.ProviderSpec, componentType string) string {
	if image := controller.GetDefaultImage(spec, componentType); image != "" {
		return image
	}
	ct, ok := spec.ComponentTypes[componentType]
	if !ok {
		return ""
	}
	for _, v := range ct.Versions {
		if v.Image != "" {
			return v.Image
		}
	}
	return ""
}
