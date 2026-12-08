package tenant

import (
	"fmt"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// resolveMeteringAdmission resolves the tenant's admission configuration and
// projects its read-only Redis credential. Metering applies to every tenant;
// the ADR requires no per-tenant installation step.
func resolveMeteringAdmission(
	mtc, aitenant *unstructured.Unstructured,
	resources []unstructured.Unstructured,
	tenantID, gatewayNamespace string,
) (*AdmissionConfig, error) {
	tenantKey, ok := ConfigNamespace(aitenant)
	if !ok || tenantKey == "" {
		return nil, fmt.Errorf("metering is enabled but AITenant %s has no status.tenantNamespace", aitenant.GetName())
	}
	admission, err := AdmissionConfigFor(mtc, tenantKey)
	if err != nil {
		return nil, fmt.Errorf("read metering admission settings: %w", err)
	}
	if err := configureSharedAdmissionCredential(resources, tenantID, gatewayNamespace, admission); err != nil {
		return nil, fmt.Errorf("configure metering credential: %w", err)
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
// shared ExtProc chain for a tenant.
func configurePraxisChain(
	mtc, aitenant *unstructured.Unstructured,
	resources []unstructured.Unstructured,
	tenantID, gatewayNamespace string,
	apiTranslation bool,
	maxBodyBytes int64,
	responseBodyMode string,
) error {
	admission, err := resolveMeteringAdmission(mtc, aitenant, resources, tenantID, gatewayNamespace)
	if err != nil {
		return err
	}
	if err := configureSharedExtProc(resources, tenantID, gatewayNamespace, apiTranslation, maxBodyBytes, responseBodyMode, admission); err != nil {
		return fmt.Errorf("configure shared ExtProc: %w", err)
	}
	return nil
}
