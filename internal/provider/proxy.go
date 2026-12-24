package provider

import (
	"encoding/json"
	"fmt"
	"slices"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/provider-percona-server-mysql/definition/components"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/openeverest/provider-percona-server-mysql/internal/common"
)

func proxyTypeOf(comp corev1alpha1.ComponentSpec, topology string) string {
	if comp.Type != "" {
		return comp.Type
	}
	return defaultProxyType(topology)
}

// proxyOptOutWarning is the admission warning for replicas: 0.
const proxyOptOutWarning = "spec.components[proxy].replicas is 0: the cluster runs without a proxy, which the Percona operator treats as unsafe; clients must connect to MySQL directly and follow primary changes themselves"

// validateProxy enforces the operator's proxy rules on the proxy, which is
// deployed with its defaults when absent:
//   - async: only haproxy
//   - group-replication: haproxy or router
//
// replicas: 0 turns it off (with a warning); any other size of at least 1
// is allowed (see allowAnyLayout).
func validateProxy(inst *corev1alpha1.Instance) (field.ErrorList, []string) {
	proxy := inst.Spec.Components[common.ComponentProxy]
	path := field.NewPath("spec", "components").Key(common.ComponentProxy)
	topology := effectiveTopologyType(inst)
	supported := []string{common.ProxyTypeHAProxy}
	if topology == common.TopologyGroupReplication {
		supported = append(supported, common.ProxyTypeRouter)
	}

	var errs field.ErrorList
	if proxyType := proxyTypeOf(proxy, topology); !slices.Contains(supported, proxyType) {
		errs = append(errs, field.NotSupported(path.Child("type"), proxyType, supported))
	}
	if proxy.Replicas != nil && *proxy.Replicas < 0 {
		errs = append(errs, field.Invalid(path.Child("replicas"), *proxy.Replicas, "must be 0 (no proxy) or more"))
	}
	errs = append(errs, validateRequestsWithinLimits(proxy, path)...)
	if optedOut(proxy) {
		return errs, []string{proxyOptOutWarning}
	}
	return errs, nil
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
// HAProxy and Router cannot both be enabled. An absent proxy is deployed as
// if {}; only replicas: 0 sets unsafeFlags.proxy to run without one.
func applyProxy(cr *psv1.PerconaServerMySQL, inst *corev1alpha1.Instance, spec *corev1alpha1.ProviderSpec) error {
	proxy := inst.Spec.Components[common.ComponentProxy]
	if optedOut(proxy) {
		cr.Spec.Proxy = psv1.ProxySpec{
			HAProxy: &psv1.HAProxySpec{Enabled: false},
			Router:  &psv1.MySQLRouterSpec{Enabled: false},
		}
		cr.Spec.Unsafe.Proxy = true
		return nil
	}

	topology := effectiveTopologyType(inst)
	proxyType := proxyTypeOf(proxy, topology)
	image := imageForComponentType(spec, proxyType, proxy.Version, proxy.Image)
	if image == "" {
		return fmt.Errorf("cannot resolve image for %q type %q", common.ComponentProxy, proxyType)
	}

	pod := componentPodSpec(proxy, image, defaultProxyReplicas, proxyResources(proxy, topology), podComponentProxy)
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
