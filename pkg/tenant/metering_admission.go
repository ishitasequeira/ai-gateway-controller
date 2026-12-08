package tenant

import (
	"fmt"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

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
		return DefaultAdmissionConfig(tenantKey), fmt.Errorf("read metering admission settings: %w", err)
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
