package tenant

import (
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
	if cfg.SecretName != MeteringRedisCredentialSecretName {
		t.Fatalf("unexpected secret name: %q", cfg.SecretName)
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
		"fail-open": {AnnotationMeteringFailOpen: "yes"},
		"timeout":   {AnnotationMeteringTimeout: "-5"},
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
	}
	rendered := sharedExtProcConfig(false, DefaultExtProcMaxBodyBytes, cfg)
	for _, want := range []string{
		"- filter: admission",
		"redis_url_file: " + cfg.RedisURLFile,
		"tenant: ai-tenant-acme",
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
	cfg := &AdmissionConfig{Tenant: "ai-tenant-acme", SecretName: MeteringRedisCredentialSecretName}
	if err := configureSharedAdmissionCredential(resources, tenantID, gatewayNamespace, cfg); err != nil {
		t.Fatal(err)
	}

	volumes, _, err := unstructured.NestedSlice(resources[0].Object, "spec", "template", "spec", "volumes")
	if err != nil || len(volumes) != 1 {
		t.Fatalf("expected one volume, got %v (err=%v)", volumes, err)
	}
	volume, _ := volumes[0].(map[string]any)
	if volume["name"] != "metering-credentials" {
		t.Fatalf("unexpected volume: %#v", volume)
	}
	projected, _ := volume["projected"].(map[string]any)
	sources, _ := projected["sources"].([]any)
	secret, _ := sources[0].(map[string]any)["secret"].(map[string]any)
	if secret["name"] != cfg.SecretName {
		t.Fatalf("unexpected secret name: %#v", secret)
	}

	containers, _, err := unstructured.NestedSlice(resources[0].Object, "spec", "template", "spec", "containers")
	if err != nil {
		t.Fatal(err)
	}
	container, _ := containers[0].(map[string]any)
	mounts, _ := container["volumeMounts"].([]any)
	mount, _ := mounts[0].(map[string]any)
	if mount["mountPath"] != MeteringCredentialDir || mount["readOnly"] != true {
		t.Fatalf("unexpected mount: %#v", mount)
	}
}
