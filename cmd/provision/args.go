package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// ProvisionInput carries the validated provisioning parameters.
type ProvisionInput struct {
	ChatwootBaseURL string
	AccountID       int
	InboxName       string
	LidmoBaseURL    string
	AssetFrom       string
	PublicBaseURL   string // no trailing slash
	EnvOut          string // path of the 0600 file receiving generated secrets
	AdminToken      string // from CHATWOOT_API_TOKEN only
	LidmoAPIKey     string // from LIDMO_API_KEY only
}

// parseProvisionArgs validates flags and env. Pure: no I/O. The admin token
// is read only from CHATWOOT_API_TOKEN (never a flag) and never appears in errors.
func parseProvisionArgs(args []string, env func(string) string) (ProvisionInput, error) {
	var in ProvisionInput
	fs := flag.NewFlagSet("provision", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&in.ChatwootBaseURL, "chatwoot-base-url", "", "Chatwoot base URL (https)")
	fs.IntVar(&in.AccountID, "account-id", 0, "Chatwoot account id (> 0)")
	fs.StringVar(&in.InboxName, "inbox-name", "", "name of the API inbox to create")
	fs.StringVar(&in.LidmoBaseURL, "lidmo-base-url", "", "lidmo-bsp base URL (https)")
	fs.StringVar(&in.AssetFrom, "asset-from", "", "WhatsApp phone_number_id")
	fs.StringVar(&in.PublicBaseURL, "public-base-url", "", "public base URL of this connector (https)")
	fs.StringVar(&in.EnvOut, "env-out", "lidmo-chatwoot.provision.env", "0600 file receiving generated secrets")
	if err := fs.Parse(args); err != nil {
		return ProvisionInput{}, err
	}
	for _, r := range []struct{ name, val string }{
		{"-chatwoot-base-url", in.ChatwootBaseURL}, {"-inbox-name", in.InboxName},
		{"-lidmo-base-url", in.LidmoBaseURL}, {"-asset-from", in.AssetFrom},
		{"-public-base-url", in.PublicBaseURL}, {"-env-out", in.EnvOut},
	} {
		if strings.TrimSpace(r.val) == "" {
			return ProvisionInput{}, fmt.Errorf("%s is required", r.name)
		}
	}
	if in.AccountID <= 0 {
		return ProvisionInput{}, errors.New("-account-id must be > 0")
	}
	for _, u := range []struct{ name, val string }{
		{"-chatwoot-base-url", in.ChatwootBaseURL}, {"-lidmo-base-url", in.LidmoBaseURL},
		{"-public-base-url", in.PublicBaseURL},
	} {
		p, err := url.Parse(u.val)
		if err != nil || p.Scheme != "https" || p.Hostname() == "" {
			return ProvisionInput{}, fmt.Errorf("%s must be an absolute https URL with a host", u.name)
		}
	}
	in.PublicBaseURL = strings.TrimRight(in.PublicBaseURL, "/")
	if in.AdminToken = strings.TrimSpace(env("CHATWOOT_API_TOKEN")); in.AdminToken == "" {
		return ProvisionInput{}, errors.New("CHATWOOT_API_TOKEN env var is required")
	}
	if in.LidmoAPIKey = strings.TrimSpace(env("LIDMO_API_KEY")); in.LidmoAPIKey == "" {
		return ProvisionInput{}, errors.New("LIDMO_API_KEY env var is required")
	}
	return in, nil
}
