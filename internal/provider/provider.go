package provider

import (
	"fmt"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	psversion "github.com/percona/percona-server-mysql-operator/pkg/version"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	backupv1 "github.com/openeverest/openeverest/api/v2/backup/v1"
	monitoringv1 "github.com/openeverest/openeverest/api/v2/monitoring/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	"github.com/openeverest/provider-percona-server-mysql/definition/backupclasses"
	"github.com/openeverest/provider-percona-server-mysql/internal/common"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Operator finalizers (percona-server-mysql-operator pkg/naming).
const (
	finalizerDeletePodsInOrder = "percona.com/delete-mysql-pods-in-order"
	finalizerDeleteMySQLPVC    = "percona.com/delete-mysql-pvc"
)

// Compile-time check that Provider implements the required interface.
var _ controller.ProviderInterface = (*Provider)(nil)
var _ controller.ReferenceValidator = (*Provider)(nil)

// Provider implements controller.ProviderInterface for the
// provider-percona-server-mysql provider.
type Provider struct {
	controller.BaseProvider
}

// New creates a new Provider instance.
func New() *Provider {
	p := &Provider{}
	p.BaseProvider = controller.BaseProvider{
		ProviderName: common.ProviderName,

		SchemeFuncs: []func(*runtime.Scheme) error{
			psv1.AddToScheme,
			// Sync lists MonitoringBindings and the conformance harness's
			// scheme has only these.
			monitoringv1.AddToScheme,
		},

		WatchConfigs: []controller.WatchConfig{
			controller.WatchOwned(
				&psv1.PerconaServerMySQL{},
			),
			controller.WatchExternal(&backupv1.Restore{},
				handler.EnqueueRequestsFromMapFunc(enqueueRestoreInstance()),
			),
		},
	}
	p.SetShippedBackupClasses(backupclasses.Shipped())
	return p
}

// Sync ensures all required resources exist and are configured correctly.
//
// This is the main reconciliation logic. Create or update your
// operator's custom resource(s) based on the Instance spec.
func (p *Provider) Sync(c *controller.Context) error {
	l := log.FromContext(c.Context())
	l.Info("Syncing instance", "name", c.Name())

	// The PS operator toggles cluster.Spec.Pause directly while a
	// PerconaServerMySQLRestore runs (see the psrestore controller). Sync
	// must not fight that by re-asserting the desired spec (which defaults
	// Pause back to false) while a restore is in flight.
	activeRestore, err := hasActiveRestoreForInstance(c, c.Namespace(), c.Name())
	if err != nil {
		return fmt.Errorf("check active restores for %q: %w", c.Name(), err)
	}
	if activeRestore {
		l.Info("Skipping spec sync while restore is active", "name", c.Name())
		return nil
	}

	providerSpec, err := c.ProviderSpec()
	if err != nil {
		return fmt.Errorf("get provider spec: %w", err)
	}

	bundleComponents := map[string]string{}
	bundleName := controller.EffectiveVersionBundleName(providerSpec, c.Instance())

	if bundleName != "" {
		bundle, err := controller.ResolveVersionBundle(providerSpec, bundleName)
		if err != nil {
			return fmt.Errorf("resolve version bundle %q: %w", bundleName, err)
		}

		bundleComponents = bundle.Components
	}

	engine, ok := c.Instance().Spec.Components[common.ComponentEngine]
	if !ok {
		return fmt.Errorf("instance spec missing %q component", common.ComponentEngine)
	}

	// Deleting an Instance deletes its data: the operator removes the MySQL
	// pods in order, then their volumes and the users and internal Secrets.
	meta := c.ObjectMeta(c.Name())
	meta.Finalizers = []string{finalizerDeletePodsInOrder, finalizerDeleteMySQLPVC}
	cluster := &psv1.PerconaServerMySQL{
		ObjectMeta: meta,
		Spec: psv1.PerconaServerMySQLSpec{
			CRVersion: psversion.Version(),

			SecretsName:    credentialsSecret(c.Name()),
			UpdateStrategy: appsv1.RollingUpdateStatefulSetStrategyType,
		},
	}

	if err := moveUsersSecret(c, cluster.Spec.SecretsName); err != nil {
		return err
	}

	tls, err := tlsParameters(c)
	if err != nil {
		return err
	}
	configureTLS(c, cluster, tls)

	// Configure the MySQL engine.
	engineVersion := engine.Version
	if engineVersion == "" {
		engineVersion = bundleComponents[common.ComponentEngine]
	}

	if engine.Image != "" {
		cluster.Spec.MySQL.Image = engine.Image
	} else if engineVersion != "" {
		cluster.Spec.MySQL.Image = controller.GetImageForVersion(
			providerSpec,
			common.ComponentEngine,
			engineVersion,
		)
	}

	if cluster.Spec.MySQL.Image == "" {
		cluster.Spec.MySQL.Image = controller.GetDefaultImage(
			providerSpec,
			"mysql",
		)
	}

	if cluster.Spec.MySQL.Image == "" {
		return fmt.Errorf(
			"cannot resolve MySQL image: set engine.image or engine.version",
		)
	}

	cluster.Spec.MySQL.Size = replicasOr(engine, defaultEngineReplicas)
	cluster.Spec.MySQL.Resources = resources(engine)
	// Validate requires storage.size; capacity is never defaulted.
	if engine.Storage == nil || engine.Storage.Size.IsZero() {
		return fmt.Errorf("instance spec missing %q component storage.size", common.ComponentEngine)
	}
	cluster.Spec.MySQL.VolumeSpec = &psv1.VolumeSpec{
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimSpec{
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: engine.Storage.Size,
				},
			},
			StorageClassName: engine.Storage.StorageClass,
		},
	}

	applySchedulingPolicy(&cluster.Spec.MySQL.PodSpec, schedulingPolicyOr(engine, podComponentEngine))

	if err := applyEngineConfiguration(cluster, engine); err != nil {
		return fmt.Errorf("apply engine configuration: %w", err)
	}
	applyTLSMode(cluster, tls)

	applyEngineExpose(cluster, engine)

	topologyType := effectiveTopologyType(c.Instance())

	switch topologyType {
	case common.TopologyAsync:
		cluster.Spec.MySQL.ClusterType = psv1.ClusterTypeAsync
	case common.TopologyGroupReplication:
		cluster.Spec.MySQL.ClusterType = psv1.ClusterTypeGR
	default:
		return fmt.Errorf("instance spec has unsupported topology type %q", topologyType)
	}

	allowAnyLayout(cluster)

	cluster.Spec.MySQL.AutoRecovery = true

	if err := applyOrchestrator(cluster, c.Instance(), providerSpec); err != nil {
		return fmt.Errorf("apply orchestrator: %w", err)
	}

	if err := applyProxy(cluster, c.Instance(), providerSpec); err != nil {
		return fmt.Errorf("apply proxy: %w", err)
	}

	if err := applyMonitoring(c, cluster, providerSpec); err != nil {
		return fmt.Errorf("apply monitoring: %w", err)
	}

	if err := applyBackupSettings(c, cluster); err != nil {
		return fmt.Errorf("apply backup settings: %w", err)
	}

	if err := gateTLSNames(c, cluster); err != nil {
		return fmt.Errorf("gate TLS names: %w", err)
	}

	if err := c.Apply(cluster); err != nil {
		return fmt.Errorf("apply PerconaServerMySQL %q: %w", c.Name(), err)
	}

	l.Info("PerconaServerMySQL cluster synced", "cluster", c.Name())

	return nil
}

// Status returns the current status of the PerconaServerMySQL resource.
func (p *Provider) Status(
	c *controller.Context,
) (controller.Status, error) {
	l := log.FromContext(c.Context())
	l.Info("Computing status", "name", c.Name())

	cluster := &psv1.PerconaServerMySQL{}

	if err := c.Get(cluster, c.Name()); err != nil {
		if errors.IsNotFound(err) {
			return controller.Progressing("waiting for PerconaServerMySQL resource"), nil
		}

		return controller.Status{}, fmt.Errorf("get PerconaServerMySQL %q: %w", c.Name(), err)
	}

	status, err := clusterStatus(c, cluster)
	if err != nil {
		return controller.Status{}, err
	}

	return withEngineStorageSize(c, cluster, status)
}

// clusterStatus maps the state of the PerconaServerMySQL resource to the
// Instance's status.
func clusterStatus(
	c *controller.Context,
	cluster *psv1.PerconaServerMySQL,
) (controller.Status, error) {
	// A restore drives the engine through paused, starting and momentarily
	// ready states, so reading the phase off the engine alone makes the
	// Instance flap between Restoring, Provisioning and Ready while one is
	// in flight. The Restore CR reaching a terminal state is what ends the
	// restore, so let it own the phase for as long as it is running.
	activeRestore, err := hasActiveRestoreForInstance(c, c.Namespace(), c.Name())
	if err != nil {
		return controller.Status{}, fmt.Errorf("check active restores for %q: %w", c.Name(), err)
	}
	if activeRestore {
		return controller.Restoring("Restore is running"), nil
	}

	switch cluster.Status.State {
	case psv1.StateReady:
		details, err := connectionDetails(c, cluster)
		if err != nil {
			return controller.Status{}, fmt.Errorf(
				"get connection details for PerconaServerMySQL %q: %w", c.Name(), err,
			)
		}

		return controller.ReadyWithConnectionDetails(details), nil
	case psv1.StateError:
		return controller.Failed("PerconaServerMySQL cluster is in error state"), nil
	case psv1.StatePaused, psv1.StateStopping:
		return controller.Progressing("PerconaServerMySQL cluster is paused"), nil
	case psv1.StateInitializing:
		return controller.Progressing("PerconaServerMySQL cluster is initializing"), nil
	default:
		return controller.Progressing("waiting for PerconaServerMySQL to become ready"), nil
	}
}

func connectionDetails(
	c *controller.Context,
	cluster *psv1.PerconaServerMySQL,
) (controller.ConnectionDetails, error) {
	secret := &corev1.Secret{}
	if err := c.Get(secret, cluster.Spec.SecretsName); err != nil {
		return controller.ConnectionDetails{}, fmt.Errorf(
			"get secret %q: %w", cluster.Spec.SecretsName, err,
		)
	}

	password, ok := secret.Data[string(psv1.UserRoot)]
	if !ok {
		return controller.ConnectionDetails{}, fmt.Errorf(
			"secret %q missing %q key", cluster.Spec.SecretsName, psv1.UserRoot,
		)
	}

	details := controller.ConnectionDetails{
		Type:     "mysql",
		Provider: common.ProviderName,
		Host:     cluster.Status.Host,
		Port:     "3306",
		Username: string(psv1.UserRoot),
		Password: string(password),
	}

	// Clients verify the instance's certificate against this CA
	// (the operator's own CA is not publicly trusted).
	ca, err := tlsConnectionCA(c, cluster)
	if err != nil {
		return controller.ConnectionDetails{}, err
	}
	if len(ca) > 0 {
		details.AdditionalProperties = map[string]string{caKey: string(ca)}
	}

	return details, nil
}

// Cleanup handles deletion of provider-managed resources.
//
// Called when the Instance has a deletion timestamp set.
// Delete any resources that are not automatically cleaned up
// via owner references.
func (p *Provider) Cleanup(c *controller.Context) error {
	l := log.FromContext(c.Context())
	l.Info("Cleaning up instance", "name", c.Name())

	cluster := &psv1.PerconaServerMySQL{}

	if err := c.Get(cluster, c.Name()); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("get PerconaServerMySQL %q for cleanup: %w", c.Name(), err)
	}

	if !cluster.GetDeletionTimestamp().IsZero() {
		return controller.WaitFor("waiting for PerconaServerMySQL to be deleted")
	}

	if err := c.Delete(cluster); err != nil {
		if errors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("delete PerconaServerMySQL %q: %w", c.Name(), err)
	}

	return controller.WaitFor("waiting for PerconaServerMySQL to be deleted")
}
