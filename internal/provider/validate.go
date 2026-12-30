package provider

import (
	"fmt"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// Validate checks the rules about the Instance alone. The runtime runs it once
// the Instance matches the topologies, components, versions and parameter
// schemas the Provider declares.
func (p *Provider) Validate(in controller.ValidationInput) controller.ValidationResult {
	engineErrs, warnings := validateEngine(in.Instance)
	errs := engineErrs
	orchErrs, orchWarnings := validateOrchestrator(in.Instance)
	errs = append(errs, orchErrs...)
	proxyErrs, proxyWarnings := validateProxy(in.Instance)
	errs = append(errs, proxyErrs...)
	errs = append(errs, validateTLS(in.Instance)...)
	errs = append(errs, validateTLSTransition(in.Instance, in.Old)...)
	errs = append(errs, validateBackupScheduleNames(in.Instance.Spec.Backup)...)
	warnings = append(warnings, orchWarnings...)
	warnings = append(warnings, proxyWarnings...)
	return controller.ValidationResult{Errors: errs, Warnings: warnings}
}

// engineNoMemoryLimitWarning is the admission warning for an engine without
// a memory limit.
const engineNoMemoryLimitWarning = "spec.components[engine].resources sets no memory limit: the MySQL pods run without one, " +
	"are among the first evicted under node memory pressure, and MySQL keeps its built-in buffer sizes; " +
	"set resources.limits.memory, or start from a preset (kubectl get clusterinstancepresets)"

// validateEngine checks the engine:
//   - replicas are optional (Sync falls back to defaultEngineReplicas) but,
//     when set, at least 1: the operator rejects a MySQL size of 0. Any other
//     size is allowed (see allowAnyLayout);
//   - storage.size is required: capacity is never defaulted;
//   - resources are optional, and absent or {} mean no requests or limits
//     (with a warning). Resources that set anything must set limits.memory,
//     because MySQL sizes its buffers from the memory limit; a CPU limit is
//     never required;
//   - requests are within limits.
func validateEngine(inst *corev1alpha1.Instance) (field.ErrorList, []string) {
	engine, ok := inst.Spec.Components[common.ComponentEngine]
	if !ok {
		return nil, nil
	}
	path := field.NewPath("spec", "components").Key(common.ComponentEngine)
	var errs field.ErrorList
	var warnings []string
	if engine.Replicas != nil && *engine.Replicas < 1 {
		errs = append(errs, field.Invalid(path.Child("replicas"), *engine.Replicas, "must be at least 1"))
	}
	if engine.Storage == nil || engine.Storage.Size.IsZero() {
		errs = append(errs, field.Required(path.Child("storage", "size"),
			"set the size of each MySQL node's volume, for example 25Gi, or start from a preset (kubectl get clusterinstancepresets)"))
	}
	r := engine.Resources
	switch {
	case r == nil || (len(r.Limits) == 0 && len(r.Requests) == 0):
		warnings = append(warnings, engineNoMemoryLimitWarning)
	default:
		if _, ok := r.Limits[corev1.ResourceMemory]; !ok {
			errs = append(errs, field.Required(path.Child("resources", "limits", "memory"),
				"MySQL sizes its buffers from the memory limit, so resources that set anything must set one; "+
					"leave resources out for no requests or limits"))
		}
	}
	return append(errs, validateRequestsWithinLimits(engine, path)...), warnings
}

// validateRequestsWithinLimits rejects a request above the limit of the
// same resource, which Kubernetes would reject when creating the pod.
func validateRequestsWithinLimits(comp corev1alpha1.ComponentSpec, path *field.Path) field.ErrorList {
	if comp.Resources == nil {
		return nil
	}
	var errs field.ErrorList
	for _, name := range slices.Sorted(maps.Keys(comp.Resources.Requests)) {
		request := comp.Resources.Requests[name]
		limit, ok := comp.Resources.Limits[name]
		if ok && request.Cmp(limit) > 0 {
			errs = append(errs, field.Invalid(path.Child("resources", "requests", string(name)), request.String(),
				fmt.Sprintf("must not be above resources.limits.%s (%s)", name, limit.String())))
		}
	}
	return errs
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
