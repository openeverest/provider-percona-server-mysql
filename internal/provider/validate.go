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
	var errs field.ErrorList
	errs = append(errs, validateEngine(in.Instance)...)
	orchErrs, orchWarnings := validateOrchestrator(in.Instance)
	errs = append(errs, orchErrs...)
	proxyErrs, proxyWarnings := validateProxy(in.Instance)
	errs = append(errs, proxyErrs...)
	errs = append(errs, validateTLS(in.Instance)...)
	errs = append(errs, validateTLSTransition(in.Instance, in.Old)...)
	errs = append(errs, validateBackupScheduleNames(in.Instance.Spec.Backup)...)
	return controller.ValidationResult{Errors: errs, Warnings: append(orchWarnings, proxyWarnings...)}
}

// validateEngine checks the engine:
//   - replicas are optional (Sync falls back to defaultEngineReplicas) but,
//     when set, at least 1: the operator rejects a MySQL size of 0. Any other
//     size is allowed (see allowAnyLayout);
//   - resources that set anything must set limits.memory: the group replaces
//     the default as a whole, and MySQL sizes its buffers from the memory
//     limit, so without one it could take the whole node. {} (no requests or
//     limits) stays allowed, and a CPU limit is never required;
//   - requests are within limits.
func validateEngine(inst *corev1alpha1.Instance) field.ErrorList {
	engine, ok := inst.Spec.Components[common.ComponentEngine]
	if !ok {
		return nil
	}
	path := field.NewPath("spec", "components").Key(common.ComponentEngine)
	var errs field.ErrorList
	if engine.Replicas != nil && *engine.Replicas < 1 {
		errs = append(errs, field.Invalid(path.Child("replicas"), *engine.Replicas, "must be at least 1"))
	}
	if r := engine.Resources; r != nil && (len(r.Limits) > 0 || len(r.Requests) > 0) {
		if _, ok := r.Limits[corev1.ResourceMemory]; !ok {
			errs = append(errs, field.Required(path.Child("resources", "limits", "memory"),
				"resources replaces the default as a whole, so when it sets anything it must set a memory limit; "+
					"set resources: {} for no requests or limits"))
		}
	}
	return append(errs, validateRequestsWithinLimits(engine, path)...)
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
