package config

import (
	"fmt"
	"strings"
	"testing"
)

// setValidEnv sets every required variable to a valid value. Individual tests
// override one variable to exercise a single validation rule.
func setValidEnv(t *testing.T) {
	t.Helper()
	t.Setenv("LIDMO_BASE_URL", "https://bsp.lidmo.example")
	t.Setenv("LIDMO_API_KEY", "lidmo-key")
	t.Setenv("LIDMO_ASSET_FROM", "15550001111")
	t.Setenv("LIDMO_WEBHOOK_SECRET", "lidmo-webhook-secret")
	t.Setenv("CHATWOOT_BASE_URL", "https://chatwoot.example")
	t.Setenv("CHATWOOT_ACCOUNT_ID", "7")
	t.Setenv("CHATWOOT_INBOX_IDENTIFIER", "inbox-identifier")
	t.Setenv("CHATWOOT_INBOX_ID", "12")
	t.Setenv("CHATWOOT_API_TOKEN", "chatwoot-admin-token")
	t.Setenv("CHATWOOT_WEBHOOK_SECRET", "chatwoot-webhook-secret")
	t.Setenv("PUBLIC_BASE_URL", "https://connector.example")
	t.Setenv("PORT", "9090")
}

func TestLoad_RejectsNonHTTPSLidmoBaseURL(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("LIDMO_BASE_URL", "http://bsp.lidmo.example")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("expected error for non-https LIDMO_BASE_URL, got nil")
	}
	if !strings.Contains(err.Error(), "LIDMO_BASE_URL") {
		t.Fatalf("error should name LIDMO_BASE_URL, got: %v", err)
	}
}

func TestLoad_RejectsNonHTTPSPublicBaseURL(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("PUBLIC_BASE_URL", "http://connector.example")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("expected error for non-https PUBLIC_BASE_URL, got nil")
	}
	if !strings.Contains(err.Error(), "PUBLIC_BASE_URL") {
		t.Fatalf("error should name PUBLIC_BASE_URL, got: %v", err)
	}
}

func TestLoad_RejectsZeroAccountID(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("CHATWOOT_ACCOUNT_ID", "0")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("expected error for CHATWOOT_ACCOUNT_ID=0, got nil")
	}
	if !strings.Contains(err.Error(), "CHATWOOT_ACCOUNT_ID") {
		t.Fatalf("error should name CHATWOOT_ACCOUNT_ID, got: %v", err)
	}
}

func TestLoad_RejectsMissingAPIKey(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("LIDMO_API_KEY", "")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("expected error for missing LIDMO_API_KEY, got nil")
	}
	if !strings.Contains(err.Error(), "LIDMO_API_KEY") {
		t.Fatalf("error should name LIDMO_API_KEY, got: %v", err)
	}
}

func TestLoad_TrimsTrailingSlashFromBaseURLs(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("LIDMO_BASE_URL", "https://bsp.lidmo.example/")
	t.Setenv("CHATWOOT_BASE_URL", "https://chatwoot.example/")
	t.Setenv("PUBLIC_BASE_URL", "https://connector.example/")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.LidmoBaseURL != "https://bsp.lidmo.example" {
		t.Errorf("LidmoBaseURL = %q, want trailing slash trimmed", cfg.LidmoBaseURL)
	}
	if cfg.ChatwootBaseURL != "https://chatwoot.example" {
		t.Errorf("ChatwootBaseURL = %q, want trailing slash trimmed", cfg.ChatwootBaseURL)
	}
	if cfg.PublicBaseURL != "https://connector.example" {
		t.Errorf("PublicBaseURL = %q, want trailing slash trimmed", cfg.PublicBaseURL)
	}
}

func TestLoad_DefaultsPortTo8080(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("PORT", "")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Port != 8080 {
		t.Errorf("Port = %d, want 8080", cfg.Port)
	}
}

func TestLoad_HappyPath(t *testing.T) {
	// Arrange
	setValidEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := Config{
		LidmoBaseURL:           "https://bsp.lidmo.example",
		LidmoAPIKey:            "lidmo-key",
		LidmoAssetFrom:         "15550001111",
		LidmoWebhookSecret:     "lidmo-webhook-secret",
		ChatwootBaseURL:        "https://chatwoot.example",
		ChatwootAccountID:      7,
		ChatwootInboxID:        "inbox-identifier",
		ChatwootInboxNumericID: 12,
		ChatwootAPIToken:       "chatwoot-admin-token",
		ChatwootWebhookSecret:  "chatwoot-webhook-secret",
		PublicBaseURL:          "https://connector.example",
		Port:                   9090,
	}
	if cfg != want {
		t.Errorf("Load() = %+v, want %+v", cfg, want)
	}
}

func TestConfig_RedactsSecretsInFormatting(t *testing.T) {
	// Arrange
	setValidEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	secrets := []string{
		cfg.LidmoAPIKey,
		cfg.ChatwootAPIToken,
		cfg.LidmoWebhookSecret,
		cfg.ChatwootWebhookSecret,
	}

	// Act
	formats := map[string]string{
		"%+v": fmt.Sprintf("%+v", cfg),
		"%#v": fmt.Sprintf("%#v", cfg),
		"%v":  fmt.Sprintf("%v", cfg),
	}

	// Assert
	for verb, out := range formats {
		for _, secret := range secrets {
			if strings.Contains(out, secret) {
				t.Errorf("%s output leaks secret %q: %s", verb, secret, out)
			}
		}
		if !strings.Contains(out, "[REDACTED]") {
			t.Errorf("%s output should contain [REDACTED]: %s", verb, out)
		}
	}
	if !strings.Contains(fmt.Sprintf("%+v", cfg), "https://bsp.lidmo.example") {
		t.Error("non-secret fields should still be shown")
	}
}

func TestLoad_RejectsHTTPSWithoutHost(t *testing.T) {
	cases := []struct {
		name  string
		field string
		value string
	}{
		{"lidmo empty host", "LIDMO_BASE_URL", "https://"},
		{"lidmo port-only host", "LIDMO_BASE_URL", "https://:443"},
		{"chatwoot empty host", "CHATWOOT_BASE_URL", "https://"},
		{"public empty host", "PUBLIC_BASE_URL", "https://:443"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			setValidEnv(t)
			t.Setenv(tc.field, tc.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Fatalf("expected error for %s=%q, got nil", tc.field, tc.value)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error should name %s, got: %v", tc.field, err)
			}
		})
	}
}

func TestLoad_TrimsAllTrailingSlashes(t *testing.T) {
	// Arrange
	setValidEnv(t)
	t.Setenv("PUBLIC_BASE_URL", "https://connector.example//")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.PublicBaseURL != "https://connector.example" {
		t.Errorf("PublicBaseURL = %q, want all trailing slashes trimmed", cfg.PublicBaseURL)
	}
}

func TestLoad_RejectsMissingOrInvalidNumericInboxID(t *testing.T) {
	for _, v := range []string{"", "0", "-3", "abc"} {
		setValidEnv(t)
		t.Setenv("CHATWOOT_INBOX_ID", v)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CHATWOOT_INBOX_ID") {
			t.Fatalf("CHATWOOT_INBOX_ID=%q: want error naming it, got %v", v, err)
		}
	}
}
