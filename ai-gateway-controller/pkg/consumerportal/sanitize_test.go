package consumerportal

import (
	"strings"
	"testing"
)

func TestSanitizeProxyDetailStripsGoLogTimestamps(t *testing.T) {
	raw := "[2026/11/19 05:28:38] [provider.go:57] Performing OIDC Discovery... [2026/11/19 05:28:38] [main.go:83] ERROR: Failed to initialise OAuth2 Proxy"
	got := sanitizeProxyDetail(raw)
	want := "[provider.go:57] Performing OIDC Discovery... [main.go:83] ERROR: Failed to initialise OAuth2 Proxy"
	if got != want {
		t.Fatalf("sanitizeProxyDetail = %q, want %q", got, want)
	}
	iso := "[2026-11-19T18:34:57Z] x509: certificate signed by unknown authority"
	if got := sanitizeProxyDetail(iso); got != "x509: certificate signed by unknown authority" {
		t.Fatalf("ISO format not stripped: %q", got)
	}
}

func TestUpsertProxyConditionDoesNotDowngradeDetail(t *testing.T) {
	existing := []any{map[string]any{
		"type": ConsumerPortalProxyReadyCondition, "status": "False",
		"reason":             "CrashLoopBackOff",
		"message":            proxyUnavailableMessage + ": [main.go:83] ERROR: Failed to initialise OAuth2 Proxy",
		"observedGeneration": float64(5),
	}}
	// Detail-less assessment for the same failure: the captured detail must
	// survive, and no change may be reported.
	next, changed := upsertProxyCondition(existing, map[string]any{
		"type": ConsumerPortalProxyReadyCondition, "status": "False",
		"reason": "CrashLoopBackOff", "message": proxyUnavailableMessage,
		"observedGeneration": int64(5),
	})
	if changed {
		t.Fatal("a detail-less assessment of the same failure must not rewrite the condition")
	}
	message, _ := next[0].(map[string]any)["message"].(string)
	if !strings.Contains(message, "Failed to initialise") {
		t.Fatalf("captured failure detail was downgraded: %v", next[0])
	}
}

func TestSanitizeProxyDetailRedactsURLCredentials(t *testing.T) {
	raw := "error connecting to redis: dial tcp: lookup redis.example.com: no such host (redis://maas:S3cr3t-Pa55@redis.example.com:6379/0)"
	got := sanitizeProxyDetail(raw)
	if strings.Contains(got, "S3cr3t-Pa55") {
		t.Fatalf("credentials were not redacted: %q", got)
	}
	if !strings.Contains(got, "redis://***:***@redis.example.com") {
		t.Fatalf("expected the URL with redacted userinfo, got %q", got)
	}
}

// TestSanitizeProxyDetailRedactsCredentialShapes covers the userinfo shapes a
// byte-capped log tail can carry into the condition message.
func TestSanitizeProxyDetailRedactsCredentialShapes(t *testing.T) {
	const secret = "S3cr3t-Pa55"
	for _, tc := range []struct {
		name string
		raw  string
		want string // substring the redacted text must keep
	}{
		{"full url", "dial redis://maas:" + secret + "@redis.example.com:6379/0 failed", "redis://***:***@redis.example.com"},
		{"empty username", "parse redis://:" + secret + "@redis.example.com:bad/0: invalid port", "redis://***:***@redis.example.com"},
		{"token-only userinfo", "parse redis://" + secret + "@redis.example.com:bad/0", "redis://***:***@redis.example.com"},
		{"malformed password with @", "parse redis://maas:" + secret + "@x@redis.example.com:6379/0", "redis://***:***@redis.example.com"},
		{"malformed password with /", "parse redis://maas:" + secret + "/x@redis.example.com:6379/0", "redis://***:***@redis.example.com"},
		{"scheme cut off", "maas:" + secret + "@redis.example.com:6379/0) failed", "***@redis.example.com:6379/0) failed"},
		{"scheme and username cut off, empty user", ":" + secret + "@redis.example.com:6379/0) failed", "***@redis.example.com:6379/0) failed"},
		{"tail starts inside the password", secret + "@redis.example.com:6379/0) failed", "***@redis.example.com"},
		{"cut-off userinfo mid-message", "redis error near maas:" + secret + "@redis.example.com:6379/0)", "near ***:***@redis.example.com"},
		{"tail starts inside the password after whitespace", "  " + secret + "@redis.example.com:6379/0)", "***@redis.example.com"},
		{"url later in the text", "[main.go:83] ERROR: redis://u:" + secret + "@redis.example.com/0", "[main.go:83] ERROR: redis://***:***@redis.example.com/0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeProxyDetail(tc.raw)
			if strings.Contains(got, secret) || strings.Contains(got, "S3cr3t") || strings.Contains(got, "Pa55") {
				t.Fatalf("credential survived: %q", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("sanitizeProxyDetail(%q) = %q, want it to contain %q", tc.raw, got, tc.want)
			}
		})
	}
}

// TestSanitizeProxyDetailKeepsOrdinaryDiagnostics guards against the
// redaction eating the detail the condition exists to carry.
func TestSanitizeProxyDetailKeepsOrdinaryDiagnostics(t *testing.T) {
	for _, raw := range []string{
		"[provider.go:57] Performing OIDC Discovery... [main.go:83] ERROR: Failed to initialise OAuth2 Proxy: " +
			"error initialising provider: could not create provider data: error building OIDC ProviderVerifier: " +
			"Get \"https://keycloak.example.com/realms/x/.well-known/openid-configuration\": " +
			"tls: failed to verify certificate: x509: certificate signed by unknown authority",
		"dial tcp 10.0.0.1:6379: connect: connection refused",
	} {
		want := strings.Join(strings.Fields(raw), " ")
		if r := []rune(want); len(r) > maxProxyDetailLen {
			want = "…" + string(r[len(r)-(maxProxyDetailLen-1):])
		}
		if got := sanitizeProxyDetail(raw); got != want {
			t.Fatalf("ordinary diagnostic was altered:\n got %q\nwant %q", got, want)
		}
	}
}

// TestSanitizeRedactsBeforeCap verifies a credential straddling the length
// cap is redacted rather than truncated into an unmatchable fragment.
func TestSanitizeRedactsBeforeCap(t *testing.T) {
	prefix := strings.Repeat("x", maxProxyDetailLen-12) + " "
	got := sanitizeProxyDetail(prefix + "redis://maas:S3cr3t-Pa55@redis.example.com")
	if strings.Contains(got, "S3cr") {
		t.Fatalf("a credential at the cap boundary leaked: %q", got)
	}
}

// TestUpsertProxyConditionDropsUnsafeKeptDetail verifies the no-downgrade
// rule does not preserve detail that fails the current redaction (published
// by an older build).
func TestUpsertProxyConditionDropsUnsafeKeptDetail(t *testing.T) {
	existing := []any{map[string]any{
		"type": ConsumerPortalProxyReadyCondition, "status": "False",
		"reason":             "CrashLoopBackOff",
		"message":            proxyUnavailableMessage + ": S3cr3t@redis.example.com:6379/0)",
		"observedGeneration": float64(5),
	}}
	next, changed := upsertProxyCondition(existing, map[string]any{
		"type": ConsumerPortalProxyReadyCondition, "status": "False",
		"reason": "CrashLoopBackOff", "message": proxyUnavailableMessage,
		"observedGeneration": int64(5),
	})
	if !changed {
		t.Fatal("unsafe kept detail must be replaced")
	}
	condition, ok := next[0].(map[string]any)
	if !ok {
		t.Fatalf("condition is %T", next[0])
	}
	if message := condition["message"]; message != proxyUnavailableMessage {
		t.Fatalf("message = %v, want the detail-less message", message)
	}
}

// TestSanitizeProxyDetailKeepsRootCause uses a termination message captured
// from a crash-looping proxy on a live cluster: the root cause sits at the
// end of the last log line, past the length cap, and must survive.
func TestSanitizeProxyDetailKeepsRootCause(t *testing.T) {
	raw := "[2026/12/01 00:23:16] [provider.go:57] Performing OIDC Discovery...\n" +
		"[2026/12/01 00:23:16] [main.go:83] ERROR: Failed to initialise OAuth2 Proxy: error initialising provider: " +
		"could not create provider data: error building OIDC ProviderVerifier: could not get verifier builder: " +
		"error while discovery OIDC configuration: failed to discover OIDC configuration: " +
		"unexpected status \"404\": {\"error\":\"Realm does not exist\"}"
	got := sanitizeProxyDetail(raw)
	if !strings.HasSuffix(got, `unexpected status "404": {"error":"Realm does not exist"}`) {
		t.Fatalf("root cause was dropped: %q", got)
	}
	if strings.Contains(got, "Performing OIDC Discovery") || strings.Contains(got, "2026/12/01") {
		t.Fatalf("non-fatal line or timestamp kept: %q", got)
	}
	if n := len([]rune(got)); n > maxProxyDetailLen {
		t.Fatalf("detail is %d runes, cap is %d", n, maxProxyDetailLen)
	}
	if again := sanitizeProxyDetail(raw); again != got {
		t.Fatalf("not deterministic: %q vs %q", got, again)
	}
}
