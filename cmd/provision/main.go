// Command provision is the one-shot operator onboarding for lidmo-chatwoot:
// it creates the Chatwoot API inbox + webhook and registers the lidmo-bsp
// relay WebhookEndpoint. Secrets are written to a 0600 file, never printed.
//
// Webhook choice: only the Chatwoot ACCOUNT webhook is registered (documented
// to return a secret and sign deliveries with X-Chatwoot-Timestamp and
// HMAC-SHA256 of "timestamp.body"). The API inbox is created without webhook_url
// so there is one delivery stream and one secret (CHATWOOT_WEBHOOK_SECRET).
// The account webhook covers every inbox in the account; the bridge must ignore
// other inboxes.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

	// Open the secrets file BEFORE any remote call: the relay returns its
	// signing secret only once, so a pre-existing file must fail fast.
	sf, err := openSecretFile(in.EnvOut)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			sf.Close()
			os.Remove(in.EnvOut)
		}
	}()

	// Exactly one Chatwoot delivery stream: the account webhook (message_created),
	// whose secret signs with X-Chatwoot-Timestamp + HMAC("ts.body"). The inbox
	// is created without its own webhook_url.
	cw := chatwoot.NewClient(in.ChatwootBaseURL, in.AccountID, "", in.AdminToken, hc)
	inboxIdent, inboxID, err := cw.CreateApiInbox(ctx, in.InboxName)
	if err != nil {
		return fmt.Errorf("create chatwoot inbox: %w", err)
	}
	cwSecret, err := cw.CreateWebhook(ctx, chatwootURL)
	if err != nil {
		return fmt.Errorf("create chatwoot webhook (inbox %s/%d already created): %w", inboxIdent, inboxID, err)
	}
	ld := lidmo.NewClient(in.LidmoBaseURL, in.LidmoAPIKey, hc)
	lidmoSecret, err := ld.RegisterWebhookEndpoint(ctx, lidmoURL, []string{in.AssetFrom}, []string{"message.received", "message.status"})
	if err != nil {
		return fmt.Errorf("register lidmo webhook endpoint (inbox %s/%d already created): %w", inboxIdent, inboxID, err)
	}

	content := fmt.Sprintf("CHATWOOT_INBOX_IDENTIFIER=%s\nCHATWOOT_INBOX_ID=%d\nCHATWOOT_WEBHOOK_SECRET=%s\nLIDMO_WEBHOOK_SECRET=%s\n", inboxIdent, inboxID, cwSecret, lidmoSecret)
	if _, err := sf.WriteString(content); err != nil {
		return fmt.Errorf("write %s: %w", in.EnvOut, err)
	}
	if err := sf.Close(); err != nil {
		return fmt.Errorf("write %s: %w", in.EnvOut, err)
	}
	ok = true

	fmt.Println("inbox_identifier:", inboxIdent)
	fmt.Println("inbox_id (numeric):", inboxID)
	fmt.Println("chatwoot account webhook URL (message_created, the single signed stream):", chatwootURL)
	fmt.Println("lidmo webhook URL:", lidmoURL)
	fmt.Printf("secrets written (0600) to %s\n", in.EnvOut)
	fmt.Println("Copy CHATWOOT_INBOX_IDENTIFIER, CHATWOOT_INBOX_ID, CHATWOOT_WEBHOOK_SECRET and LIDMO_WEBHOOK_SECRET from it into the service environment,")
	fmt.Println("together with CHATWOOT_API_TOKEN and LIDMO_API_KEY (not stored), then delete the file.")
	return nil
}

// openSecretFile creates path exclusively with mode 0600.
func openSecretFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("secrets file %s already exists: move or remove it before retrying (nothing was provisioned)", path)
		}
		return nil, err
	}
	return f, nil
}
