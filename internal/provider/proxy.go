package provider

import (
	"encoding/json"
	"fmt"
	"slices"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/provider-percona-server-mysql/definition/components"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

func defaultProxyType(topology string) string {
	if topology == common.TopologyGroupReplication {
		return common.ProxyTypeRouter
	}
	return common.ProxyTypeHAProxy
}

func proxyTypeOf(comp corev1alpha1.ComponentSpec, topology string) string {
	if comp.Type != "" {
		return comp.Type
	}
	return defaultProxyType(topology)
}

// validateProxy enforces operator proxy rules:
//   - async: only haproxy
//   - group-replication: haproxy or router
//
// Omitting the component is allowed; applyProxy sets unsafeFlags.proxy.
// Any size of at least 1 is allowed (see allowAnyLayout).
func validateProxy(inst *corev1alpha1.Instance) field.ErrorList {
	proxy, enabled := inst.Spec.Components[common.ComponentProxy]
	if !enabled {
		return nil
	}

	path := field.NewPath("spec", "components").Key(common.ComponentProxy)
	topology := effectiveTopologyType(inst)
	supported := []string{common.ProxyTypeHAProxy}
	if topology == common.TopologyGroupReplication {
		supported = append(supported, common.ProxyTypeRouter)
	}

	var errs field.ErrorList
	proxyType := proxyTypeOf(proxy, topology)
	if !slices.Contains(supported, proxyType) {
		errs = append(errs, field.NotSupported(path.Child("type"), proxyType, supported))
	} else if proxyType == common.ProxyTypeRouter {
		errs = append(errs, validateRouterMemory(proxy, topology, path)...)
	}
	if proxy.Replicas != nil && *proxy.Replicas < 1 {
		errs = append(errs, field.Invalid(path.Child("replicas"), *proxy.Replicas, "must be at least 1"))
	}
	return errs
}

// validateRouterMemory requires MySQL Router's memory limit, the one the
// Instance sets or the topology's default, to be at least routerMinMemory.
// No limit at all ({}) is accepted. groupreplication's default meets it; a
// topology whose default proxy resources are HAProxy's (async, should it ever
// allow Router) would need them set explicitly.
func validateRouterMemory(proxy corev1alpha1.ComponentSpec, topology string, path *field.Path) field.ErrorList {
	limit, ok := proxyResources(proxy, topology).Limits[corev1.ResourceMemory]
	if !ok || limit.Cmp(routerMinMemory) >= 0 {
		return nil
	}
	msg := fmt.Sprintf("MySQL Router needs a memory limit of at least %s", routerMinMemory.String())
	if proxy.Resources == nil {
		return field.ErrorList{field.Invalid(path.Child("resources"), nil,
			fmt.Sprintf("%s; the %s default is %s, so set resources", msg, topology, limit.String()))}
	}
	return field.ErrorList{field.Invalid(path.Child("resources", "limits", "memory"), limit.String(), msg)}
}

// proxyConfigurationFromComponent extracts the raw proxy configuration text
// from a component's parameters, if any. Unlike the mysql component's
// configuration, this is passed through verbatim rather than parsed as a
// YAML key/value document, since the operator applies it as raw config
// file content (haproxy.cfg or mysqlrouter.conf).
func proxyConfigurationFromComponent(proxy corev1alpha1.ComponentSpec) (string, error) {
	if proxy.Parameters == nil || len(proxy.Parameters.Raw) == 0 {
		return "", nil
	}

	params := &components.ProxyParameters{}
	if err := json.Unmarshal(proxy.Parameters.Raw, params); err != nil {
		return "", fmt.Errorf("decode %q component parameters: %w", common.ComponentProxy, err)
	}
	return params.Configuration, nil
}

// applyProxy maps Instance.spec.components.proxy onto the operator CR.
// HAProxy and Router cannot both be enabled. Omitting the component on async
// or group-replication sets unsafeFlags.proxy so the operator accepts no proxy.
func applyProxy(cr *psv1.PerconaServerMySQL, inst *corev1alpha1.Instance, spec *corev1alpha1.ProviderSpec) error {
	proxy, enabled := inst.Spec.Components[common.ComponentProxy]
	if !enabled {
		cr.Spec.Proxy = psv1.ProxySpec{
			HAProxy: &psv1.HAProxySpec{Enabled: false},
			Router:  &psv1.MySQLRouterSpec{Enabled: false},
		}
		switch effectiveTopologyType(inst) {
		case common.TopologyAsync, common.TopologyGroupReplication:
			cr.Spec.Unsafe.Proxy = true
		}
		return nil
	}

	topology := effectiveTopologyType(inst)
	proxyType := proxyTypeOf(proxy, topology)
	image := imageForComponentType(spec, proxyType, proxy.Version, proxy.Image)
	if image == "" {
		return fmt.Errorf("cannot resolve image for %q type %q", common.ComponentProxy, proxyType)
	}

	pod := componentPodSpec(proxy, image, defaultProxySize)
	pod.Resources = proxyResources(proxy, topology)
	configuration, err := proxyConfigurationFromComponent(proxy)
	if err != nil {
		return err
	}
	pod.Configuration = configuration

	var expose psv1.ServiceExpose
	if proxy.Service != nil {
		expose = serviceExposeFromComponent(proxy.Service)
	}

	cr.Spec.Unsafe.Proxy = false
	switch proxyType {
	case common.ProxyTypeHAProxy:
		cr.Spec.Proxy.HAProxy = &psv1.HAProxySpec{Enabled: true, Expose: expose, PodSpec: pod}
		cr.Spec.Proxy.Router = &psv1.MySQLRouterSpec{Enabled: false}
	case common.ProxyTypeRouter:
		cr.Spec.Proxy.Router = &psv1.MySQLRouterSpec{Enabled: true, Expose: expose, PodSpec: pod}
		cr.Spec.Proxy.HAProxy = &psv1.HAProxySpec{Enabled: false}
	default:
		return fmt.Errorf("unsupported proxy type %q", proxyType)
	}
	return nil
}
