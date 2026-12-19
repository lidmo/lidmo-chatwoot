// Package lidmo is a minimal client for the lidmo-bsp public HTTP API.
package lidmo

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
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
)

const (
	// SignatureHeader carries the relay HMAC: "sha256=<hex>".
	SignatureHeader = "X-Lidmo-Signature-256"
	maxJSONResponse = 1 << 20
	maxMediaBytes   = 64 << 20
)

// HTTPError is a non-2xx lidmo-bsp response. The body is not retained.
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("lidmo: unexpected status %d", e.Status) }

// IsSuspended reports whether err is the billing guard's 402 Payment Required
// (service_suspended / service_deactivated). It is terminal: do not retry.
func IsSuspended(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == http.StatusPaymentRequired
}

// IsClientError reports whether err is a terminal 4xx from lidmo (invalid
// recipient, unsupported combination, ...). 408 and 429 are transient and
// excluded: retrying them is correct.
func IsClientError(err error) bool {
	var he *HTTPError
	if !errors.As(err, &he) {
		return false
	}
	return he.Status >= 400 && he.Status < 500 &&
		he.Status != http.StatusRequestTimeout && he.Status != http.StatusTooManyRequests
}

// MediaRef describes outbound media (ID from UploadMedia).
type MediaRef struct {
	Kind     string `json:"kind"`
	ID       string `json:"id,omitempty"`
	Caption  string `json:"caption,omitempty"`
	Filename string `json:"filename,omitempty"`
}

// SendRequest is an outbound message. ClientReference is the idempotency key.
type SendRequest struct {
	From, To, Type  string
	Text            string
	Media           *MediaRef
	ClientReference string
}

// Client talks to lidmo-bsp with an API key (Bearer).
type Client struct {
	base   string
	apiKey string
	httpc  *http.Client
}

// NewClient builds a client. A nil httpc uses http.DefaultClient.
func NewClient(baseURL, apiKey string, httpc *http.Client) *Client {
	if httpc == nil {
		httpc = http.DefaultClient
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), apiKey: apiKey, httpc: httpc}
}

func (c *Client) do(ctx context.Context, method, u string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, errors.New("lidmo: build request failed")
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		// Do not surface url.Error: it embeds the URL (may carry query data).
		return nil, fmt.Errorf("lidmo: transport error: %w", unwrapCtx(err))
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = resp.Body.Close()
		return nil, &HTTPError{Status: resp.StatusCode}
	}
	return resp, nil
}

func unwrapCtx(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// jsonTimeout is the flat bound for JSON API calls. Media streaming is bounded
// only by the caller's context.
var jsonTimeout = 10 * time.Second

func (c *Client) postJSON(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, jsonTimeout)
	defer cancel()
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, c.base+path, bytes.NewReader(b), "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSONResponse))
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponse)).Decode(out)
}

// SendMessage enqueues an outbound WhatsApp message (POST /v1/messages).
func (c *Client) SendMessage(ctx context.Context, m SendRequest) error {
	body := map[string]any{
		"channel": "whatsapp",
		"from":    m.From,
		"to":      m.To,
		"type":    m.Type,
	}
	if m.Text != "" {
		body["text"] = map[string]string{"body": m.Text}
	}
	if m.Media != nil {
		body["media"] = m.Media
	}
	if m.ClientReference != "" {
		body["client_reference"] = m.ClientReference
	}
	return c.postJSON(ctx, "/v1/messages", body, nil)
}

// UploadMedia uploads outbound media (POST /v1/media?asset=, multipart "file").
func (c *Client) UploadMedia(ctx context.Context, asset, filename, contentType string, data io.Reader) (string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeQuotes(filename)))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(part, io.LimitReader(data, maxMediaBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxMediaBytes {
		return "", errors.New("lidmo: media too large")
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	resp, err := c.do(ctx, http.MethodPost, c.base+"/v1/media?asset="+url.QueryEscape(asset), &buf, mw.FormDataContentType())
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponse)).Decode(&out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("lidmo: upload returned no media id")
	}
	return out.ID, nil
}

func escapeQuotes(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r", "", "\n", "").Replace(s)
}

// DownloadMedia fetches inbound media. A relative path (as in relay events) is
// prefixed with the base URL; an absolute URL must point at the base URL so the
// API key is never sent elsewhere.
func (c *Client) DownloadMedia(ctx context.Context, mediaURLOrPath string) ([]byte, string, error) {
	u := mediaURLOrPath
	switch {
	case strings.HasPrefix(u, "//"):
		return nil, "", errors.New("lidmo: media url is not on the lidmo-bsp host")
	case strings.HasPrefix(u, "/"):
		u = c.base + u
	case strings.HasPrefix(u, c.base+"/"):
	default:
		return nil, "", errors.New("lidmo: media url is not on the lidmo-bsp host")
	}
	resp, err := c.do(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) > maxMediaBytes {
		return nil, "", errors.New("lidmo: media too large")
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// RegisterWebhookEndpoint registers the relay endpoint and returns the signing
// secret generated by lidmo-bsp (POST /v1/webhook-endpoints).
func (c *Client) RegisterWebhookEndpoint(ctx context.Context, endpointURL string, assetIDs, eventTypes []string) (string, error) {
	in := map[string]any{
		"url":                endpointURL,
		"channels":           []string{"whatsapp"},
		"asset_external_ids": assetIDs,
		"event_types":        eventTypes,
	}
	var out struct {
		SigningSecret string `json:"signing_secret"`
	}
	if err := c.postJSON(ctx, "/v1/webhook-endpoints", in, &out); err != nil {
		return "", err
	}
	if out.SigningSecret == "" {
		return "", errors.New("lidmo: no signing secret returned")
	}
	return out.SigningSecret, nil
}

// VerifyRelaySignature checks "sha256=<hex HMAC-SHA256(secret, body)>".
func VerifyRelaySignature(secret, header string, body []byte) bool {
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil || len(got) == 0 {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}
