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
		UsernameFile: MeteringCredentialDir + "/" + MeteringRedisUsernameFile,
		PasswordFile: MeteringCredentialDir + "/" + MeteringRedisPasswordFile,
	}
	rendered := sharedExtProcConfig(false, DefaultExtProcMaxBodyBytes, cfg)
	for _, want := range []string{
		"- filter: admission",
		"redis_url_file: " + cfg.RedisURLFile,
		"redis_username_file: " + cfg.UsernameFile,
		"redis_password_file: " + cfg.PasswordFile,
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
