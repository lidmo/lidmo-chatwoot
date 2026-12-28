// Command lidmo-chatwoot bridges Lidmo WhatsApp conversations and Chatwoot.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"strconv"
	"syscall"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/bridge"
	"github.com/lidmo/lidmo-chatwoot/internal/chatwoot"
	"github.com/lidmo/lidmo-chatwoot/internal/config"
	"github.com/lidmo/lidmo-chatwoot/internal/httpserver"
	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
	"github.com/lidmo/lidmo-chatwoot/internal/store"
)

const (
	maxAttachmentBytes = 64 << 20
	attachmentTimeout  = 120 * time.Second
	webhookMaxSkew     = 5 * time.Minute
	shutdownTimeout    = 10 * time.Second
	defaultStorePath   = "lidmo-chatwoot.db"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	storePath := os.Getenv("STORE_PATH")
	if storePath == "" {
		storePath = defaultStorePath
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.Port))
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	if err := run(ctx, cfg, storePath, ln); err != nil {
		log.Fatalf("run: %v", err)
	}
}

// run wires every component, serves on ln until ctx is cancelled, then shuts
// down gracefully. It returns nil on a clean shutdown.
func run(ctx context.Context, cfg config.Config, storePath string, ln net.Listener) error {
	st, err := store.Open(storePath)
	if err != nil {
		return fmt.Errorf("store: %w", err)
	}
	defer st.Close()

	apiClient := &http.Client{Timeout: 10 * time.Second}
	mediaClient := &http.Client{Timeout: 0} // bounded by request contexts

	cw := chatwoot.NewClient(cfg.ChatwootBaseURL, cfg.ChatwootAccountID, cfg.ChatwootInboxID, cfg.ChatwootAPIToken, apiClient).
		WithWebhookSecret(cfg.ChatwootWebhookSecret)
	// The lidmo client takes one http.Client and also streams media, so it gets
	// the no-timeout client.
	ld := lidmo.NewClient(cfg.LidmoBaseURL, cfg.LidmoAPIKey, mediaClient)

	br := bridge.NewBridge(cw, ld, st).
		WithOutbound(ld, cw, newAttachmentFetcher(mediaClient, cfg.ChatwootBaseURL, cfg.ChatwootAPIToken), st, cfg.LidmoAssetFrom, cfg.ChatwootInboxNumericID)

	handler := httpserver.New(cfg, br, st, httpserver.Verifiers{
		Relay: func(sig string, body []byte, now time.Time) bool {
			return lidmo.VerifyRelaySignature(cfg.LidmoWebhookSecret, sig, body, now)
		},
		Chatwoot: func(ts, sig string, body []byte) bool {
			if !timestampFresh(ts, time.Now()) {
				return false
			}
			return cw.VerifyWebhookSignatureAt(ts, sig, body)
		},
	})

	srv := &http.Server{
		Handler:           handler,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

// timestampFresh reports whether ts (unix seconds) is within the replay window.
func timestampFresh(ts string, now time.Time) bool {
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	d := now.Sub(time.Unix(sec, 0))
	if d < 0 {
		d = -d
	}
	return d <= webhookMaxSkew
}

// attachmentFetcher downloads Chatwoot attachments. The admin token is sent
// only to the Chatwoot host (same scheme and host as the configured base URL)
// and is stripped on any redirect that changes scheme or host. Neither the URL
// nor the token is ever logged or put in errors.
type attachmentFetcher struct {
	client   *http.Client
	baseURL  *url.URL
	token    string
	maxBytes int64
	timeout  time.Duration
}

func newAttachmentFetcher(client *http.Client, chatwootBaseURL, token string) *attachmentFetcher {
	b, _ := url.Parse(chatwootBaseURL)
	return &attachmentFetcher{client: client, baseURL: b, token: token, maxBytes: maxAttachmentBytes, timeout: attachmentTimeout}
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && a.Scheme == b.Scheme && a.Host == b.Host
}

func (f *attachmentFetcher) DownloadAttachment(ctx context.Context, rawURL string) ([]byte, string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, "", "", errors.New("attachment: invalid url")
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", "", errors.New("attachment: build request failed")
	}
	if sameOrigin(u, f.baseURL) {
		req.Header.Set("api_access_token", f.token)
	}

	c := *f.client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("attachment: too many redirects")
		}
		if !sameOrigin(r.URL, f.baseURL) {
			r.Header.Del("api_access_token")
		}
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, "", "", errors.New("attachment: request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", "", fmt.Errorf("attachment: unexpected status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, f.maxBytes+1))
	if err != nil {
		return nil, "", "", errors.New("attachment: read failed")
	}
	if int64(len(data)) > f.maxBytes {
		return nil, "", "", errors.New("attachment: too large")
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		name = ""
	}
	return data, name, resp.Header.Get("Content-Type"), nil
}
