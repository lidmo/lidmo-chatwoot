// Command provision is the one-shot operator onboarding for lidmo-chatwoot:
// it creates the Chatwoot API inbox + webhook and registers the lidmo-bsp
// relay WebhookEndpoint. Secrets are written to a 0600 file, never printed.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/chatwoot"
	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "provision:", err)
		os.Exit(1)
	}
}

func run() error {
	in, err := parseProvisionArgs(os.Args[1:], os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		fmt.Fprintln(os.Stderr, "usage: provision -chatwoot-base-url URL -account-id N -inbox-name NAME -lidmo-base-url URL -asset-from ID -public-base-url URL [-env-out FILE]")
		fmt.Fprintln(os.Stderr, "env: CHATWOOT_API_TOKEN (admin token), LIDMO_API_KEY")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	hc := &http.Client{Timeout: 10 * time.Second}

	chatwootURL := in.PublicBaseURL + "/webhooks/chatwoot"
	lidmoURL := in.PublicBaseURL + "/webhooks/lidmo"

	cw := chatwoot.NewClient(in.ChatwootBaseURL, in.AccountID, "", in.AdminToken, hc)
	inboxID, cwSecret, err := cw.CreateApiInbox(ctx, in.InboxName, chatwootURL)
	if err != nil {
		return fmt.Errorf("create chatwoot inbox: %w", err)
	}
	if err := cw.CreateWebhook(ctx, chatwootURL); err != nil {
		return fmt.Errorf("create chatwoot webhook (inbox %s already created): %w", inboxID, err)
	}
	ld := lidmo.NewClient(in.LidmoBaseURL, in.LidmoAPIKey, hc)
	lidmoSecret, err := ld.RegisterWebhookEndpoint(ctx, lidmoURL, []string{in.AssetFrom}, []string{"message.received", "message.status"})
	if err != nil {
		return fmt.Errorf("register lidmo webhook endpoint (inbox %s already created): %w", inboxID, err)
	}

	content := fmt.Sprintf("CHATWOOT_INBOX_IDENTIFIER=%s\nCHATWOOT_WEBHOOK_SECRET=%s\nLIDMO_WEBHOOK_SECRET=%s\n", inboxID, cwSecret, lidmoSecret)
	if err := writeSecretFile(in.EnvOut, content); err != nil {
		return fmt.Errorf("write %s: %w", in.EnvOut, err)
	}

	fmt.Println("inbox_identifier:", inboxID)
	fmt.Println("chatwoot webhook URL:", chatwootURL)
	fmt.Println("lidmo webhook URL:", lidmoURL)
	fmt.Printf("secrets written (0600) to %s\n", in.EnvOut)
	fmt.Println("Copy CHATWOOT_INBOX_IDENTIFIER, CHATWOOT_WEBHOOK_SECRET and LIDMO_WEBHOOK_SECRET from it into the service environment,")
	fmt.Println("together with CHATWOOT_API_TOKEN and LIDMO_API_KEY (not stored), then delete the file.")
	return nil
}

// writeSecretFile creates path exclusively with mode 0600.
func writeSecretFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
