package tenant

import (
	"fmt"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// configureMeteringRuntime projects the shared read-only Redis credential and
// opens the egress the admission reads need. Both apply to the shared
// Gateway-namespace ExtProc only: the tenant-local ExternalModel copy reads no
// admission flags and must not reference a Gateway-namespace Secret.
func configureMeteringRuntime(
	resources []unstructured.Unstructured,
	admission *AdmissionConfig,
	namingID, gatewayNamespace string,
) error {
	if err := configureSharedAdmissionCredential(resources, namingID, gatewayNamespace, admission); err != nil {
		return fmt.Errorf("configure metering credential: %w", err)
	}
	if err := ensureMeteringEgress(resources, namingID, gatewayNamespace); err != nil {
		return fmt.Errorf("allow Redis egress for admission: %w", err)
	}
	return nil
}

// ensureMeteringEgress opens TCP 6379 from the Praxis pods to the shared Redis
// instance. The vendored NetworkPolicy allows DNS and the API server only, so
// without this rule every admission read fails and, in the default fail-closed
// mode, denies all traffic. The endpoint comes from the operator-provided
// shared URL secret and may live outside the cluster, so the rule is
// port-scoped: no namespace or pod selector describes it. A missing policy is
// left alone: SkipNetworkPolicy removes it before this runs.
func ensureMeteringEgress(resources []unstructured.Unstructured, namingID, gatewayNamespace string) error {
	policy := findResource(resources, "NetworkPolicy", PayloadProcessingNetworkPolicyName(namingID), gatewayNamespace)
	if policy == nil {
		return nil
	}
	egress, _, err := unstructured.NestedSlice(policy.Object, "spec", "egress")
	if err != nil {
		return fmt.Errorf("read payload-processing NetworkPolicy egress: %w", err)
	}
	for _, rule := range egress {
		entry, ok := rule.(map[string]any)
		if !ok {
			continue
		}
		ports, _ := entry["ports"].([]any)
		for _, rawPort := range ports {
			port, ok := rawPort.(map[string]any)
			if !ok {
				continue
			}
			if port["protocol"] == "TCP" && port["port"] == meteringRedisPort {
				return nil // already open: keep the render idempotent
			}
		}
	}
	egress = append(egress, map[string]any{
		"ports": []any{map[string]any{"protocol": "TCP", "port": meteringRedisPort}},
	})
	if err := unstructured.SetNestedSlice(policy.Object, egress, "spec", "egress"); err != nil {
		return fmt.Errorf("write payload-processing NetworkPolicy egress: %w", err)
	}
	return nil
}

// resolveMeteringAdmission resolves the tenant's admission configuration.
// Metering applies to every tenant; the ADR requires no per-tenant
// installation step.
//
// An invalid per-tenant override must not leave an earlier fail-open chain
// applied, so a validation failure returns the default fail-closed
// configuration together with the error: callers apply that chain and only
// then surface the validation error.
func resolveMeteringAdmission(
	mtc, aitenant *unstructured.Unstructured,
) (*AdmissionConfig, error) {
	tenantKey, ok := ConfigNamespace(aitenant)
	if !ok || tenantKey == "" {
		return nil, fmt.Errorf("metering is enabled but AITenant %s has no status.tenantNamespace", aitenant.GetName())
	}
	admission, err := AdmissionConfigFor(mtc, tenantKey)
	if err != nil {
		// The returned configuration keeps every valid override and defaults
		// only the malformed one to its fail-closed value, so the caller can
		// apply it before reporting the typo.
		return admission, fmt.Errorf("read metering admission settings: %w", err)
	}
	return admission, nil
}

// resolveSharedExtProcSettings resolves the MaaS-owned translation permission
// and the resulting response mode and body bound for the shared chain.
func resolveSharedExtProcSettings(mtc *unstructured.Unstructured, log logr.Logger) (bool, int64, string, error) {
	apiTranslation, err := APITranslationEnabled(mtc)
	if err != nil {
		return false, 0, "", fmt.Errorf("read authoritative MaaS apiTranslation setting: %w", err)
	}
	maxBodyBytes := resolveExtProcMaxBodyBytes(mtc, log)
	responseBodyMode := constrainExtProcResponseBodyMode(
		resolveExtProcResponseBodyMode(mtc, log), apiTranslation, false, log)
	return apiTranslation, maxBodyBytes, responseBodyMode, nil
}

// configurePraxisChain applies the metering admission configuration and the
// shared ExtProc chain for a tenant. It returns the resolved admission
// configuration (nil only when it could not be resolved at all) and any
// validation error, so the caller can project the credential after the
// ExternalModel split and report a malformed override after the apply.
func configurePraxisChain(
	mtc, aitenant *unstructured.Unstructured,
	resources []unstructured.Unstructured,
	tenantID, gatewayNamespace string,
	apiTranslation bool,
	maxBodyBytes int64,
	responseBodyMode string,
) (*AdmissionConfig, error) {
	admission, admissionErr := resolveMeteringAdmission(mtc, aitenant)
	if admission == nil {
		return nil, admissionErr
	}
	if err := configureSharedExtProc(resources, tenantID, gatewayNamespace, apiTranslation, maxBodyBytes, responseBodyMode, admission); err != nil {
		return nil, fmt.Errorf("configure shared ExtProc: %w", err)
	}
	return admission, admissionErr
}
