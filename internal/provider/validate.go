package provider

import (
	"k8s.io/apimachinery/pkg/util/validation/field"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// Validate checks the rules about the Instance alone. The runtime runs it once
// the Instance matches the topologies, components, versions and parameter
// schemas the Provider declares.
func (p *Provider) Validate(in controller.ValidationInput) controller.ValidationResult {
	var errs field.ErrorList
	errs = append(errs, validateEngine(in.Instance)...)
	errs = append(errs, validateOrchestrator(in.Instance)...)
	errs = append(errs, validateProxy(in.Instance)...)
	errs = append(errs, validateTLS(in.Instance)...)
	errs = append(errs, validateTLSTransition(in.Instance, in.Old)...)
	errs = append(errs, validateBackupScheduleNames(in.Instance.Spec.Backup)...)
	return controller.ValidationResult{Errors: errs}
}

// validateEngine checks the engine's replicas, which are optional (Sync falls
// back to defaultEngineReplicas) but, when set, must be at least 1: the
// operator rejects a MySQL size of 0. Any other size is allowed (see
// allowAnyLayout).
func validateEngine(inst *corev1alpha1.Instance) field.ErrorList {
	engine, ok := inst.Spec.Components[common.ComponentEngine]
	if !ok || engine.Replicas == nil || *engine.Replicas >= 1 {
		return nil
	}
	return field.ErrorList{field.Invalid(
		field.NewPath("spec", "components").Key(common.ComponentEngine).Child("replicas"),
		*engine.Replicas, "must be at least 1",
	)}
}

// ValidateReferences checks the rules that read other objects: the TLS
// certificate Secret, the running PerconaServerMySQL, and each backup
// schedule's Parameters against the resolved BackupClass's parametersSchema
// (a class-dependent check Validate cannot make, since it gets no Context).
func (p *Provider) ValidateReferences(c *controller.Context) (field.ErrorList, error) {
	errs, err := validateTLSReferences(c)
	if err != nil {
		return nil, err
	}
	scheduleErrs, err := validateBackupScheduleParameters(c)
	if err != nil {
		return nil, err
	}
	return append(errs, scheduleErrs...), nil
}
