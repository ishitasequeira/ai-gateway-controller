package tenant

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func meteringTenantConfig(annotations map[string]string) *unstructured.Unstructured {
	mtc := NewMaasTenantConfig()
	mtc.SetAnnotations(annotations)
	return mtc
}

func TestAdmissionConfigForDefaults(t *testing.T) {
	cfg, err := AdmissionConfigFor(meteringTenantConfig(nil), "ai-tenant-acme")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tenant != "ai-tenant-acme" || cfg.FailOpen || cfg.TimeoutMS != DefaultMeteringTimeoutMS {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.RedisURLFile != MeteringCredentialDir+"/"+MeteringRedisURLFile {
		t.Fatalf("unexpected redis url file: %q", cfg.RedisURLFile)
	}
	if cfg.UsernameFile != MeteringCredentialDir+"/"+MeteringRedisUsernameFile {
		t.Fatalf("unexpected username file: %q", cfg.UsernameFile)
	}
	if cfg.PasswordFile != MeteringCredentialDir+"/"+MeteringRedisPasswordFile {
		t.Fatalf("unexpected password file: %q", cfg.PasswordFile)
	}
	if cfg.CredentialSecretName != MeteringRedisCredentialSecretPrefix+"ai-tenant-acme" {
		t.Fatalf("unexpected credential secret name: %q", cfg.CredentialSecretName)
	}
}

func TestAdmissionConfigForOverrides(t *testing.T) {
	cfg, err := AdmissionConfigFor(meteringTenantConfig(map[string]string{
		AnnotationMeteringFailOpen: "true",
		AnnotationMeteringTimeout:  "250",
	}), "ai-tenant-acme")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.FailOpen || cfg.TimeoutMS != 250 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestAdmissionConfigForRejectsMalformedOverrides(t *testing.T) {
	for name, annotations := range map[string]map[string]string{
		"fail-open":         {AnnotationMeteringFailOpen: "yes"},
		"fail-open-numeric": {AnnotationMeteringFailOpen: "1"},
		"timeout":           {AnnotationMeteringTimeout: "-5"},
	} {
		if _, err := AdmissionConfigFor(meteringTenantConfig(annotations), "ai-tenant-acme"); err == nil {
			t.Fatalf("%s: expected an error for malformed annotation", name)
		}
	}
	if _, err := AdmissionConfigFor(meteringTenantConfig(nil), ""); err == nil {
		t.Fatal("expected an error for an empty tenant identifier")
	}
}

func TestSharedExtProcConfigRendersAdmission(t *testing.T) {
	cfg := &AdmissionConfig{
		Tenant:       "ai-tenant-acme",
		FailOpen:     false,
		TimeoutMS:    50,
		RedisURLFile: MeteringCredentialDir + "/" + MeteringRedisURLFile,
		UsernameFile: MeteringCredentialDir + "/" + MeteringRedisUsernameFile,
		PasswordFile: MeteringCredentialDir + "/" + MeteringRedisPasswordFile,
	}
	rendered := sharedExtProcConfig(false, DefaultExtProcMaxBodyBytes, cfg)
	for _, want := range []string{
		"- filter: admission",
		"redis_url_file: " + cfg.RedisURLFile,
		"redis_username_file: " + cfg.UsernameFile,
		"redis_password_file: " + cfg.PasswordFile,
		`tenant: "ai-tenant-acme"`,
		"fail_open: false",
		"timeout_ms: 50",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered chain missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(sharedExtProcConfig(false, DefaultExtProcMaxBodyBytes, nil), "filter: admission") {
		t.Fatal("admission filter must be absent when no admission config is supplied")
	}
}

func TestResolveMeteringAdmissionMalformedOverrideFailsClosed(t *testing.T) {
	aitenant := NewAITenant()
	aitenant.Object["status"] = map[string]any{"tenantNamespace": "ai-tenant-acme"}
	mtc := meteringTenantConfig(map[string]string{
		AnnotationMeteringFailOpen: "true",
		AnnotationMeteringTimeout:  "not-a-number",
	})

	admission, err := resolveMeteringAdmission(mtc, aitenant)
	if err == nil {
		t.Fatal("expected a validation error for the malformed override")
	}
	if admission == nil {
		t.Fatal("expected the fail-closed default configuration alongside the error")
	}
	if admission.FailOpen || admission.TimeoutMS != DefaultMeteringTimeoutMS {
		t.Fatalf("expected fail-closed defaults, got %+v", admission)
	}
	if admission.Tenant != "ai-tenant-acme" {
		t.Fatalf("unexpected tenant: %q", admission.Tenant)
	}
}

func TestResolveMeteringAdmissionRequiresTenantNamespace(t *testing.T) {
	if admission, err := resolveMeteringAdmission(meteringTenantConfig(nil), NewAITenant()); err == nil || admission != nil {
		t.Fatalf("expected a hard error without status.tenantNamespace, got %+v, %v", admission, err)
	}
}

// The shared credential must be projected only onto the Gateway-namespace
// Deployment: the tenant-local ExternalModel copy is created by the split and
// must not reference a Secret that exists only in the Gateway namespace.
func TestConfigureSharedAdmissionCredentialSkipsExternalModelCopy(t *testing.T) {
	tenantID := "redteam"
	gatewayNamespace := "openshift-ingress"
	tenantNamespace := "ai-tenant-redteam"
	blob, err := json.Marshal(map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{
			"name":      PayloadProcessingDeploymentName(tenantID),
			"namespace": gatewayNamespace,
			"labels":    map[string]any{LabelTenantInstance: PayloadProcessingDeploymentName(tenantID)},
		},
		"spec": map[string]any{"template": map[string]any{
			"spec": map[string]any{
				"volumes": []any{
					map[string]any{"name": "plugins-config-volume", "configMap": map[string]any{"name": "plugins"}},
					map[string]any{"name": "tls", "secret": map[string]any{"secretName": "tls"}},
				},
				"containers": []any{map[string]any{"name": "praxis-extproc"}},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var shared unstructured.Unstructured
	if err := shared.UnmarshalJSON(blob); err != nil {
		t.Fatal(err)
	}
	resources, err := SplitPostAuthResources([]unstructured.Unstructured{shared}, tenantID, gatewayNamespace, tenantNamespace)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &AdmissionConfig{Tenant: "ai-tenant-redteam", CredentialSecretName: MeteringRedisCredentialSecretPrefix + "ai-tenant-redteam"}
	if err := configureSharedAdmissionCredential(resources, tenantID, gatewayNamespace, cfg); err != nil {
		t.Fatal(err)
	}
	for _, resource := range resources {
		if resource.GetKind() != "Deployment" {
			continue
		}
		volumes, _, err := unstructured.NestedSlice(resource.Object, "spec", "template", "spec", "volumes")
		if err != nil {
			t.Fatal(err)
		}
		hasMetering := false
		for _, volume := range volumes {
			entry, _ := volume.(map[string]any)
			if entry["name"] == "metering-credentials" || entry["name"] == "metering-redis-url" {
				hasMetering = true
			}
		}
		switch resource.GetName() {
		case PayloadProcessingDeploymentName(tenantID):
			if !hasMetering {
				t.Fatal("shared Deployment is missing the metering credential volumes")
			}
		default:
			if hasMetering {
				t.Fatalf("%s must not carry the shared metering credential", resource.GetName())
			}
		}
	}
}

func TestConfigureSharedAdmissionCredential(t *testing.T) {
	tenantID := "redteam"
	gatewayNamespace := "openshift-ingress"
	resources := []unstructured.Unstructured{
		{Object: map[string]any{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]any{"name": PayloadProcessingDeploymentName(tenantID), "namespace": gatewayNamespace},
			"spec": map[string]any{"template": map[string]any{
				"spec": map[string]any{"containers": []any{map[string]any{"name": "praxis-extproc"}}},
			}},
		}},
	}
	cfg := &AdmissionConfig{Tenant: "ai-tenant-acme", CredentialSecretName: MeteringRedisCredentialSecretPrefix + "ai-tenant-acme"}
	if err := configureSharedAdmissionCredential(resources, tenantID, gatewayNamespace, cfg); err != nil {
		t.Fatal(err)
	}

	volumes, _, err := unstructured.NestedSlice(resources[0].Object, "spec", "template", "spec", "volumes")
	if err != nil || len(volumes) != 2 {
		t.Fatalf("expected two volumes, got %v (err=%v)", volumes, err)
	}
	secrets := map[string]string{}
	for _, v := range volumes {
		volume, _ := v.(map[string]any)
		projected, _ := volume["projected"].(map[string]any)
		sources, _ := projected["sources"].([]any)
		secret, _ := sources[0].(map[string]any)["secret"].(map[string]any)
		name, _ := volume["name"].(string)
		secrets[name], _ = secret["name"].(string)
	}
	if secrets["metering-redis-url"] != MeteringRedisURLSecretName {
		t.Fatalf("unexpected URL secret: %#v", secrets)
	}
	if secrets["metering-credentials"] != cfg.CredentialSecretName {
		t.Fatalf("unexpected credential secret: %#v", secrets)
	}

	containers, _, err := unstructured.NestedSlice(resources[0].Object, "spec", "template", "spec", "containers")
	if err != nil {
		t.Fatal(err)
	}
	container, _ := containers[0].(map[string]any)
	mounts, _ := container["volumeMounts"].([]any)
	if len(mounts) != 2 {
		t.Fatalf("expected two mounts, got %#v", mounts)
	}
	for _, m := range mounts {
		mount, _ := m.(map[string]any)
		if mount["mountPath"] != MeteringCredentialDir || mount["readOnly"] != true {
			t.Fatalf("unexpected mount: %#v", mount)
		}
	}
}
