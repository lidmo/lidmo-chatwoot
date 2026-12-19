// Package config loads the connector's single-tenant configuration from
// environment variables and validates it before the service starts.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	defaultPort = 8080
	redacted    = "[REDACTED]"
)

// Config holds every setting the connector needs at runtime.
type Config struct {
	LidmoBaseURL           string // absolute https
	LidmoAPIKey            string
	LidmoAssetFrom         string // phone_number_id used as `from` and asset filter
	LidmoWebhookSecret     string // WebhookEndpoint signing secret (relay HMAC)
	ChatwootBaseURL        string // absolute https
	ChatwootAccountID      int    // > 0
	ChatwootInboxID        string // inbox_identifier
	ChatwootInboxNumericID int    // numeric inbox id; outbound filters message_created by it (> 0)
	ChatwootAPIToken       string // admin token (env only)
	ChatwootWebhookSecret  string
	PublicBaseURL          string // absolute https, no trailing slash
	Port                   int    // default 8080
}

// String returns a human-readable representation with secrets redacted.
func (c Config) String() string {
	return fmt.Sprintf("{LidmoBaseURL:%s LidmoAPIKey:%s LidmoAssetFrom:%s LidmoWebhookSecret:%s ChatwootBaseURL:%s ChatwootAccountID:%d ChatwootInboxID:%s ChatwootInboxNumericID:%d ChatwootAPIToken:%s ChatwootWebhookSecret:%s PublicBaseURL:%s Port:%d}",
		c.LidmoBaseURL, redacted, c.LidmoAssetFrom, redacted, c.ChatwootBaseURL, c.ChatwootAccountID,
		c.ChatwootInboxID, c.ChatwootInboxNumericID, redacted, redacted, c.PublicBaseURL, c.Port)
}

// GoString returns the Go-syntax representation with secrets redacted.
func (c Config) GoString() string {
	return fmt.Sprintf("config.Config{LidmoBaseURL:%q, LidmoAPIKey:%q, LidmoAssetFrom:%q, LidmoWebhookSecret:%q, ChatwootBaseURL:%q, ChatwootAccountID:%d, ChatwootInboxID:%q, ChatwootInboxNumericID:%d, ChatwootAPIToken:%q, ChatwootWebhookSecret:%q, PublicBaseURL:%q, Port:%d}",
		c.LidmoBaseURL, redacted, c.LidmoAssetFrom, redacted, c.ChatwootBaseURL, c.ChatwootAccountID,
		c.ChatwootInboxID, c.ChatwootInboxNumericID, redacted, redacted, c.PublicBaseURL, c.Port)
}

// Load reads the configuration from the environment and aggregates all
// validation errors (via errors.Join) so every problem is reported at once.
// Error messages name the offending variable.
func Load() (Config, error) {
	var cfg Config
	var errs []error

	cfg.LidmoBaseURL, errs = appendURL(errs, "LIDMO_BASE_URL")
	cfg.LidmoAPIKey, errs = appendRequired(errs, "LIDMO_API_KEY")
	cfg.LidmoAssetFrom, errs = appendRequired(errs, "LIDMO_ASSET_FROM")
	cfg.LidmoWebhookSecret, errs = appendRequired(errs, "LIDMO_WEBHOOK_SECRET")
	cfg.ChatwootBaseURL, errs = appendURL(errs, "CHATWOOT_BASE_URL")
	cfg.ChatwootAccountID, errs = appendPositiveInt(errs, "CHATWOOT_ACCOUNT_ID")
	cfg.ChatwootInboxID, errs = appendRequired(errs, "CHATWOOT_INBOX_IDENTIFIER")
	cfg.ChatwootInboxNumericID, errs = appendPositiveInt(errs, "CHATWOOT_INBOX_ID")
	cfg.ChatwootAPIToken, errs = appendRequired(errs, "CHATWOOT_API_TOKEN")
	cfg.ChatwootWebhookSecret, errs = appendRequired(errs, "CHATWOOT_WEBHOOK_SECRET")
	cfg.PublicBaseURL, errs = appendURL(errs, "PUBLIC_BASE_URL")
	cfg.Port, errs = appendPort(errs, "PORT")

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// appendRequired reads a non-empty variable, recording an error if it is missing.
func appendRequired(errs []error, name string) (string, []error) {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return "", append(errs, fmt.Errorf("config: %s is required", name))
	}
	return value, errs
}

// appendURL reads an absolute https URL and returns it without a trailing slash.
func appendURL(errs []error, name string) (string, []error) {
	raw, errs := appendRequired(errs, name)
	if raw == "" {
		return "", errs
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return "", append(errs, fmt.Errorf("config: %s must be an absolute https URL", name))
	}
	return strings.TrimRight(raw, "/"), errs
}

// appendPositiveInt reads an integer greater than zero.
func appendPositiveInt(errs []error, name string) (int, []error) {
	raw, errs := appendRequired(errs, name)
	if raw == "" {
		return 0, errs
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, append(errs, fmt.Errorf("config: %s must be an integer greater than 0", name))
	}
	return n, errs
}

// appendPort reads the listening port, defaulting to 8080 when unset.
func appendPort(errs []error, name string) (int, []error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultPort, errs
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 || n > 65535 {
		return 0, append(errs, fmt.Errorf("config: %s must be a port between 1 and 65535", name))
	}
	return n, errs
}
