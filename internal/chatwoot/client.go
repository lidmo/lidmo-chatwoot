// Package chatwoot is a thin HTTP client for one Chatwoot account/inbox. It
// uses the Public (client) API for contacts and conversations and the
// Application API (admin token) for messages, private notes and provisioning.
package chatwoot

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

// userAgent is deliberately generic: it must never carry personal data.
const userAgent = "Lidmo-Chatwoot"

// maxResponseBytes bounds how much of a response body is ever read.
const maxResponseBytes = 1 << 20

// whatsappCaptionLimit is the WhatsApp media caption maximum (characters).
const whatsappCaptionLimit = 1024

// HTTPError is returned for any non-2xx Chatwoot response. The response body
// is intentionally not retained: it may echo request data.
type HTTPError struct {
	Status int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("chatwoot: unexpected status %d", e.Status)
}

// IsClientError reports whether err is a terminal Chatwoot rejection: a 4xx
// other than 408/429 (which are transient). Retrying such a request cannot
// succeed, so callers should degrade instead of retrying.
func IsClientError(err error) bool {
	var he *HTTPError
	if !errors.As(err, &he) {
		return false
	}
	return he.Status >= 400 && he.Status < 500 &&
		he.Status != http.StatusRequestTimeout && he.Status != http.StatusTooManyRequests
}

// transportError reports a network failure without the url.Error details. It
// unwraps to the context error (Canceled/DeadlineExceeded) when that was the
// cause, so callers can match it with errors.Is.
type transportError struct{ cause error }

func (e *transportError) Error() string {
	if e.cause != nil {
		return "chatwoot: transport error: " + e.cause.Error()
	}
	return "chatwoot: transport error"
}

func (e *transportError) Unwrap() error { return e.cause }

// Client talks to a single Chatwoot account and inbox.
type Client struct {
	baseURL   string
	accountID int
	inboxID   string // inbox_identifier (Public API)
	apiToken  string // Application API token; only ever sent as a header
	secret    string // webhook signing secret (see WithWebhookSecret)

	httpClient *http.Client
	// uploadClient has no flat deadline: attachment uploads are bounded by the
	// caller's context instead of the 10s JSON-call limit.
	uploadClient *http.Client
}

// NewClient builds a Client. A nil httpc gets a 10s-timeout default.
func NewClient(baseURL string, accountID int, inboxID, apiToken string, httpc *http.Client) *Client {
	if httpc == nil {
		httpc = &http.Client{Timeout: 10 * time.Second}
	}
	// Never follow redirects: Go would forward the custom api_access_token
	// header to a different host. A 3xx surfaces as an *HTTPError instead.
	hc := *httpc
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	uc := hc
	uc.Timeout = 0
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), accountID: accountID,
		inboxID: inboxID, apiToken: apiToken,
		httpClient: &hc, uploadClient: &uc,
	}
}

// WithWebhookSecret sets the secret used by VerifyWebhookSignature and returns
// the client for chaining.
func (c *Client) WithWebhookSecret(secret string) *Client {
	c.secret = secret
	return c
}

// UpsertContact creates (or reuses) a contact in the inbox and returns its
// source_id, the key used by the other Public API calls. sourceID is the
// stable external id; an empty name is omitted.
func (c *Client) UpsertContact(ctx context.Context, sourceID, name string) (string, error) {
	body := map[string]any{"identifier": sourceID}
	if name != "" {
		body["name"] = name
	}
	var out struct {
		SourceID string `json:"source_id"`
	}
	if err := c.doJSON(ctx, "/public/api/v1/inboxes/"+seg(c.inboxID)+"/contacts", false, body, &out); err != nil {
		return "", err
	}
	if out.SourceID == "" {
		return "", errors.New("chatwoot: contact response missing source_id")
	}
	return out.SourceID, nil
}

// EnsureConversation opens a conversation for the contact and returns its id.
func (c *Client) EnsureConversation(ctx context.Context, contactSourceID string) (int, error) {
	var out struct {
		ID int `json:"id"`
	}
	path := "/public/api/v1/inboxes/" + seg(c.inboxID) + "/contacts/" + seg(contactSourceID) + "/conversations"
	if err := c.doJSON(ctx, path, false, map[string]any{}, &out); err != nil {
		return 0, err
	}
	if out.ID == 0 {
		return 0, errors.New("chatwoot: conversation response missing id")
	}
	return out.ID, nil
}

func (c *Client) messagesPath(conversationID int) string {
	return fmt.Sprintf("/api/v1/accounts/%d/conversations/%d/messages", c.accountID, conversationID)
}

func (c *Client) publicMessagesPath(sourceID string, conversationID int) string {
	return fmt.Sprintf("/public/api/v1/inboxes/%s/contacts/%s/conversations/%d/messages", seg(c.inboxID), seg(sourceID), conversationID)
}

// CreateIncomingMessage posts a message as the contact into the conversation
// via the Public API (no admin token; the message is incoming by definition).
// echoID (e.g. the provider message id) lets Chatwoot prevent duplicates.
func (c *Client) CreateIncomingMessage(ctx context.Context, sourceID string, conversationID int, content, echoID string) error {
	body := map[string]any{"content": content, "echo_id": echoID}
	return c.doJSON(ctx, c.publicMessagesPath(sourceID, conversationID), false, body, nil)
}

// CreateIncomingMessageWithAttachment posts an incoming message carrying one
// file via the Public API (no admin token). Chatwoot takes files as multipart/form-data parts named
// "attachments[]" next to the "content" field. caption may be empty. The bytes
// are never logged.
func (c *Client) CreateIncomingMessageWithAttachment(ctx context.Context, sourceID string, conversationID int, caption, filename string, data io.Reader, contentType, echoID string) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if caption != "" {
		if err := mw.WriteField("content", caption); err != nil {
			return fmt.Errorf("chatwoot: encode request: %w", err)
		}
	}
	if echoID != "" {
		if err := mw.WriteField("echo_id", echoID); err != nil {
			return fmt.Errorf("chatwoot: encode request: %w", err)
		}
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="attachments[]"; filename="%s"`, quoteEscaper.Replace(filename)))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return fmt.Errorf("chatwoot: encode request: %w", err)
	}
	if _, err := io.Copy(part, data); err != nil {
		return fmt.Errorf("chatwoot: read attachment: %w", err)
	}
	if err := mw.Close(); err != nil {
		return fmt.Errorf("chatwoot: encode request: %w", err)
	}
	return c.post(ctx, c.uploadClient, c.publicMessagesPath(sourceID, conversationID), false, mw.FormDataContentType(), &buf, nil)
}

var quoteEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "")

// CreateSystemNote posts a private note via the Application API.
func (c *Client) CreateSystemNote(ctx context.Context, conversationID int, content string) error {
	body := map[string]any{"content": content, "message_type": "outgoing", "private": true}
	return c.doJSON(ctx, c.messagesPath(conversationID), true, body, nil)
}

// CreateApiInbox creates an API-channel inbox via the Application API and
// returns its public inbox_identifier and numeric id (the id appears in
// webhook payloads as conversation.inbox_id). No webhook_url is set on the inbox: the
// single signed delivery stream is the account webhook (see CreateWebhook).
func (c *Client) CreateApiInbox(ctx context.Context, name string) (inboxIdentifier string, inboxID int, err error) {
	body := map[string]any{"name": name, "channel": map[string]any{"type": "api"}}
	var out struct {
		ID              int    `json:"id"`
		InboxIdentifier string `json:"inbox_identifier"`
	}
	if err := c.doJSON(ctx, fmt.Sprintf("/api/v1/accounts/%d/inboxes", c.accountID), true, body, &out); err != nil {
		return "", 0, err
	}
	if out.InboxIdentifier == "" {
		return "", 0, errors.New("chatwoot: inbox response without inbox_identifier")
	}
	if out.ID <= 0 {
		return "", 0, errors.New("chatwoot: inbox response without id")
	}
	return out.InboxIdentifier, out.ID, nil
}

// CreateWebhook registers a message_created account webhook via the
// Application API and returns the secret Chatwoot signs its deliveries with
// (X-Chatwoot-Timestamp + X-Chatwoot-Signature = sha256 HMAC of "ts.body").
func (c *Client) CreateWebhook(ctx context.Context, webhookURL string) (secret string, err error) {
	body := map[string]any{"url": webhookURL, "name": "lidmo-chatwoot", "subscriptions": []string{"message_created"}}
	var out struct {
		Secret string `json:"secret"`
	}
	if err := c.doJSON(ctx, fmt.Sprintf("/api/v1/accounts/%d/webhooks", c.accountID), true, body, &out); err != nil {
		return "", err
	}
	if out.Secret == "" {
		return "", errors.New("chatwoot: webhook response without secret")
	}
	return out.Secret, nil
}

// VerifyWebhookSignature checks sig ("sha256=<hex>") against HMAC-SHA256 of the
// raw body with the client's webhook secret, in constant time. An unset secret
// or empty signature never validates.
func (c *Client) VerifyWebhookSignature(sig string, body []byte) bool {
	return c.verify(sig, nil, body)
}

// VerifyWebhookSignatureAt is the timestamped variant used by the PR #9 bridge:
// HMAC-SHA256(secret, timestamp + "." + body). An empty timestamp never validates.
func (c *Client) VerifyWebhookSignatureAt(timestamp, sig string, body []byte) bool {
	if timestamp == "" {
		return false
	}
	return c.verify(sig, []byte(timestamp+"."), body)
}

func (c *Client) verify(sig string, prefix, body []byte) bool {
	if c.secret == "" || sig == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(c.secret))
	mac.Write(prefix)
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(sig))
}

// MediaKind maps a Chatwoot attachment file_type to a media kind
// ("image", "audio", "video", "document"). ok is false for unsupported types.
func MediaKind(fileType string) (kind string, ok bool) {
	switch fileType {
	case "image", "audio", "video":
		return fileType, true
	case "file":
		return "document", true
	}
	return "", false
}

// PrepareCaption trims text and truncates it to the WhatsApp caption limit
// (in runes). WhatsApp audio has no captions: for kind "audio" the text is
// dropped and the loss is logged without content. logCtx is an opaque,
// content-free tag identifying the message.
func PrepareCaption(kind, text, logCtx string) string {
	caption := strings.TrimSpace(text)
	if r := []rune(caption); len(r) > whatsappCaptionLimit {
		caption = string(r[:whatsappCaptionLimit])
	}
	if kind == "audio" {
		if caption != "" {
			log.Printf("chatwoot outbound: audio caption dropped (%s)", logCtx)
		}
		return ""
	}
	return caption
}

func seg(s string) string { return url.PathEscape(s) }

// doJSON POSTs body as JSON. app selects the Application API token header.
func (c *Client) doJSON(ctx context.Context, path string, app bool, body, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("chatwoot: encode request: %w", err)
	}
	return c.post(ctx, c.httpClient, path, app, "application/json", bytes.NewReader(payload), out)
}

// post sends an already-encoded body. Transport errors are not wrapped
// verbatim because the url.Error could carry request details.
func (c *Client) post(ctx context.Context, hc *http.Client, path string, app bool, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, body)
	if err != nil {
		return errors.New("chatwoot: build request")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if app && c.apiToken != "" {
		req.Header.Set("api_access_token", c.apiToken)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &transportError{cause: ctx.Err()}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return &HTTPError{Status: resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("chatwoot: decode response: %w", err)
	}
	return nil
}
