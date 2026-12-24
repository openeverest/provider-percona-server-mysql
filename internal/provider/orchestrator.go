package provider

import (
	"fmt"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

// orchestratorOptOutWarning is the admission warning for replicas: 0.
const orchestratorOptOutWarning = "spec.components[orchestrator].replicas is 0: the async cluster runs without Orchestrator, so it has no automatic failover, which the Percona operator treats as unsafe"

// validateOrchestrator checks the async orchestrator, which is deployed with
// its defaults when absent. On group replication it is never used, and the
// runtime rejects it because the topology has no such component.
//
// replicas: 0 turns it off (with a warning); any other size of at least 1
// is allowed (see allowAnyLayout).
func validateOrchestrator(inst *corev1alpha1.Instance) (field.ErrorList, []string) {
	if effectiveTopologyType(inst) != common.TopologyAsync {
		return nil, nil
	}
	orch := inst.Spec.Components[common.ComponentOrchestrator]
	path := field.NewPath("spec", "components").Key(common.ComponentOrchestrator)
	if orch.Replicas != nil && *orch.Replicas < 0 {
		return field.ErrorList{field.Invalid(path.Child("replicas"), *orch.Replicas, "must be 0 (no Orchestrator) or more")}, nil
	}
	if optedOut(orch) {
		return nil, []string{orchestratorOptOutWarning}
	}
	return validateRequestsWithinLimits(orch, path), nil
}

// applyOrchestrator maps Instance.spec.components.orchestrator onto the
// operator CR the way PerconaServerMySQL.OrchestratorEnabled() reads it:
//
//	if GR: always off (component is ignored)
//	if async && !unsafe.Orchestrator: always on
//	else: Spec.Orchestrator.Enabled
//
// On async, an absent orchestrator is deployed as if {}, and only
// replicas: 0 sets unsafeFlags.orchestrator to run without one. Image comes
// from the version catalog unless the user overrides ComponentSpec.Image.
func applyOrchestrator(cr *psv1.PerconaServerMySQL, inst *corev1alpha1.Instance, spec *corev1alpha1.ProviderSpec) error {
	topology := effectiveTopologyType(inst)
	if topology != common.TopologyAsync {
		cr.Spec.Orchestrator = psv1.OrchestratorSpec{Enabled: false}
		cr.Spec.Unsafe.Orchestrator = false
		cr.Spec.Toolkit = nil
		return nil
	}

	orch := inst.Spec.Components[common.ComponentOrchestrator]
	if optedOut(orch) {
		cr.Spec.Orchestrator = psv1.OrchestratorSpec{Enabled: false}
		cr.Spec.Unsafe.Orchestrator = true
		return applyToolkit(cr, spec, topology)
	}

	image := imageForComponentType(spec, common.ComponentTypeOrchestrator, orch.Version, orch.Image)
	if image == "" {
		return fmt.Errorf("cannot resolve image for %q component", common.ComponentOrchestrator)
	}

	out := psv1.OrchestratorSpec{
		Enabled: true,
		PodSpec: componentPodSpec(orch, image, defaultOrchestratorReplicas, defaultOrchestratorResources, podComponentOrchestrator),
	}
	if orch.Service != nil {
		out.Expose = serviceExposeFromComponent(orch.Service)
	}

	cr.Spec.Orchestrator = out
	cr.Spec.Unsafe.Orchestrator = false
	return applyToolkit(cr, spec, topology)
}

func applyToolkit(cr *psv1.PerconaServerMySQL, spec *corev1alpha1.ProviderSpec, topology string) error {
	if topology != common.TopologyAsync || cr.Spec.Unsafe.Orchestrator {
		cr.Spec.Toolkit = nil
		return nil
	}

	image := imageForComponentType(spec, common.ComponentTypeToolkit, "", "")
	if image == "" {
		return fmt.Errorf("cannot resolve image for %q component", common.ComponentTypeToolkit)
	}

	cr.Spec.Toolkit = &psv1.ToolkitSpec{
		ContainerSpec: psv1.ContainerSpec{Image: image},
	}
	return nil
}
