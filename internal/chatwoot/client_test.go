package chatwoot

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type captured struct {
	method, path, rawQuery, contentType, userAgent, token string
	body                                                  map[string]any
}

func stub(t *testing.T, status int, resp string) (*httptest.Server, *captured) {
	t.Helper()
	c := &captured{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.method, c.path, c.rawQuery = r.Method, r.URL.EscapedPath(), r.URL.RawQuery
		c.contentType = r.Header.Get("Content-Type")
		c.userAgent = r.Header.Get("User-Agent")
		c.token = r.Header.Get("api_access_token")
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 && strings.HasPrefix(c.contentType, "application/json") {
			if err := json.Unmarshal(raw, &c.body); err != nil {
				t.Errorf("body not JSON: %v", err)
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func newTestClient(url string) *Client {
	return NewClient(url, 3, "inbox1", "tok-secret", nil)
}

func assertCommon(t *testing.T, c *captured, method, path string) {
	t.Helper()
	if c.method != method || c.path != path {
		t.Errorf("request = %s %s, want %s %s", c.method, c.path, method, path)
	}
	if c.contentType != "application/json" {
		t.Errorf("content-type = %q", c.contentType)
	}
	if c.userAgent != "Lidmo-Chatwoot" {
		t.Errorf("user-agent = %q", c.userAgent)
	}
	if c.rawQuery != "" {
		t.Errorf("unexpected query string %q", c.rawQuery)
	}
}

func TestUpsertContact_PostsSourceIDAndName(t *testing.T) {
	srv, c := stub(t, 200, `{"id":7,"source_id":"src-abc","name":"Ana"}`)
	got, err := newTestClient(srv.URL).UpsertContact(context.Background(), "5511999990000", "Ana")
	if err != nil || got != "src-abc" {
		t.Fatalf("got (%q, %v)", got, err)
	}
	assertCommon(t, c, http.MethodPost, "/public/api/v1/inboxes/inbox1/contacts")
	if c.body["identifier"] != "5511999990000" || c.body["name"] != "Ana" {
		t.Errorf("body = %v", c.body)
	}
	if c.token != "" {
		t.Errorf("public API must not carry a token")
	}
}

func TestUpsertContact_OmitsEmptyName(t *testing.T) {
	srv, c := stub(t, 200, `{"source_id":"s"}`)
	if _, err := newTestClient(srv.URL).UpsertContact(context.Background(), "id", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.body["name"]; ok {
		t.Errorf("empty name must be omitted: %v", c.body)
	}
}

func TestUpsertContact_MissingSourceID(t *testing.T) {
	srv, _ := stub(t, 200, `{"id":7}`)
	if _, err := newTestClient(srv.URL).UpsertContact(context.Background(), "id", "n"); err == nil {
		t.Fatal("want error when source_id is absent")
	}
}

func TestEnsureConversation(t *testing.T) {
	srv, c := stub(t, 200, `{"id":42,"inbox_id":3,"status":"open"}`)
	id, err := newTestClient(srv.URL).EnsureConversation(context.Background(), "src-abc")
	if err != nil || id != 42 {
		t.Fatalf("got (%d, %v)", id, err)
	}
	assertCommon(t, c, http.MethodPost, "/public/api/v1/inboxes/inbox1/contacts/src-abc/conversations")
}

func TestCreateIncomingMessage_PostsContent(t *testing.T) {
	srv, c := stub(t, 200, `{"id":99,"content":"oi"}`)
	if err := newTestClient(srv.URL).CreateIncomingMessage(context.Background(), "src-abc", 42, "oi", "wamid.1"); err != nil {
		t.Fatal(err)
	}
	assertCommon(t, c, http.MethodPost, "/public/api/v1/inboxes/inbox1/contacts/src-abc/conversations/42/messages")
	if c.token != "" {
		t.Errorf("public API must not carry the admin token: %q", c.token)
	}
	if c.body["content"] != "oi" || c.body["echo_id"] != "wamid.1" {
		t.Errorf("body = %v", c.body)
	}
}

func TestCreateSystemNote_SetsPrivateTrue(t *testing.T) {
	srv, c := stub(t, 200, `{"id":5}`)
	if err := newTestClient(srv.URL).CreateSystemNote(context.Background(), 42, "falha ao enviar"); err != nil {
		t.Fatal(err)
	}
	assertCommon(t, c, http.MethodPost, "/api/v1/accounts/3/conversations/42/messages")
	if c.token != "tok-secret" {
		t.Errorf("api_access_token = %q", c.token)
	}
	if c.body["content"] != "falha ao enviar" || c.body["private"] != true || c.body["message_type"] != "outgoing" {
		t.Errorf("body = %v", c.body)
	}
}

func TestPathSegmentsAreEscaped(t *testing.T) {
	srv, c := stub(t, 200, `{"id":1}`)
	cl := NewClient(srv.URL, 3, "a/b", "t", nil)
	if _, err := cl.EnsureConversation(context.Background(), "x?y"); err != nil {
		t.Fatal(err)
	}
	if c.path != "/public/api/v1/inboxes/a%2Fb/contacts/x%3Fy/conversations" {
		t.Errorf("path = %q", c.path)
	}
}

func TestNon2xxIsTypedErrorWithoutBodyOrToken(t *testing.T) {
	srv, _ := stub(t, 401, `{"description":"secret-body-detail"}`)
	err := newTestClient(srv.URL).CreateSystemNote(context.Background(), 2, "x")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("err = %#v, want *HTTPError 401", err)
	}
	if strings.Contains(err.Error(), "secret-body-detail") || strings.Contains(err.Error(), "tok-secret") {
		t.Errorf("error leaks body/token: %v", err)
	}
}

func TestTransportErrorDoesNotLeakToken(t *testing.T) {
	srv, _ := stub(t, 200, `{}`)
	u := srv.URL
	srv.Close()
	err := newTestClient(u).CreateSystemNote(context.Background(), 2, "x")
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		strings.Contains(err.Error(), "tok-secret") || strings.Contains(err.Error(), u) {
		t.Fatalf("err = %v", err)
	}
}

func TestRedirectIsNotFollowedAndTokenNotForwarded(t *testing.T) {
	var gotToken string
	hits := 0
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		gotToken = r.Header.Get("api_access_token")
	}))
	defer second.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, second.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer first.Close()

	err := newTestClient(first.URL).CreateSystemNote(context.Background(), 2, "x")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusTemporaryRedirect {
		t.Fatalf("err = %v, want *HTTPError 307", err)
	}
	if hits != 0 || gotToken != "" {
		t.Errorf("redirect target reached (hits=%d, token=%q)", hits, gotToken)
	}
}

func TestContextErrorsAreMatchable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newTestClient(srv.URL).CreateSystemNote(ctx, 2, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: err = %v", err)
	}
	ctx, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	err := newTestClient(srv.URL).CreateSystemNote(ctx, 2, "x")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline: err = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "tok-secret") {
		t.Errorf("leaks token: %v", err)
	}
}

func TestCreateIncomingMessageWithAttachment_SendsMultipart(t *testing.T) {
	var gotCT, gotUA, gotPath, gotToken, gotContent, gotEcho, gotFilename, gotFilePartCT string
	var gotBytes []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT, gotUA, gotPath, gotToken = r.Header.Get("Content-Type"), r.Header.Get("User-Agent"), r.URL.EscapedPath(), r.Header.Get("api_access_token")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("not multipart: %v", err)
			return
		}
		gotContent, gotEcho = r.FormValue("content"), r.FormValue("echo_id")
		fhs := r.MultipartForm.File["attachments[]"]
		if len(fhs) != 1 {
			t.Errorf("attachments[] parts = %d", len(fhs))
			return
		}
		gotFilename = fhs[0].Filename
		gotFilePartCT = fhs[0].Header.Get("Content-Type")
		f, _ := fhs[0].Open()
		gotBytes, _ = io.ReadAll(f)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	t.Cleanup(srv.Close)

	data := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3}
	err := newTestClient(srv.URL).CreateIncomingMessageWithAttachment(context.Background(), "src-abc", 42,
		"legenda", "foto.png", bytes.NewReader(data), "image/png", "wamid.2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(gotCT, "multipart/form-data") {
		t.Errorf("content-type = %q", gotCT)
	}
	if gotPath != "/public/api/v1/inboxes/inbox1/contacts/src-abc/conversations/42/messages" || gotToken != "" {
		t.Errorf("path = %q token = %q", gotPath, gotToken)
	}
	if gotUA != "Lidmo-Chatwoot" {
		t.Errorf("ua = %q", gotUA)
	}
	if gotContent != "legenda" || gotEcho != "wamid.2" || gotFilename != "foto.png" || gotFilePartCT != "image/png" || !bytes.Equal(gotBytes, data) {
		t.Errorf("content=%q echo=%q filename=%q partCT=%q bytes=%v", gotContent, gotEcho, gotFilename, gotFilePartCT, gotBytes)
	}
}

func TestCreateIncomingMessageWithAttachment_Non2xx(t *testing.T) {
	srv, _ := stub(t, 500, "secret")
	err := newTestClient(srv.URL).CreateIncomingMessageWithAttachment(context.Background(), "s", 1, "", "a.bin", strings.NewReader("x"), "", "e")
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 500 {
		t.Fatalf("err = %v", err)
	}
}

func TestAttachmentUploadNotBoundByFlatClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, 3, "i", "t", &http.Client{Timeout: 100 * time.Millisecond})
	if err := c.CreateIncomingMessageWithAttachment(context.Background(), "s", 1, "", "a.png", strings.NewReader("x"), "image/png", "e"); err != nil {
		t.Fatalf("upload must not hit the flat client timeout: %v", err)
	}
	if err := c.CreateIncomingMessage(context.Background(), "s", 1, "x", "e"); err == nil {
		t.Fatal("JSON path must still honor the client timeout")
	}
}

func TestIsClientError_400True_429False_500False(t *testing.T) {
	for st, want := range map[int]bool{400: true, 401: true, 404: true, 422: true, 408: false, 429: false, 500: false, 502: false, 302: false} {
		if got := IsClientError(&HTTPError{Status: st}); got != want {
			t.Errorf("status %d = %v, want %v", st, got, want)
		}
	}
	if IsClientError(errors.New("x")) || IsClientError(nil) {
		t.Error("non-HTTP errors are not client errors")
	}
}

func TestCreateApiInbox(t *testing.T) {
	srv, c := stub(t, 200, `{"id":9,"name":"Lidmo","inbox_identifier":"abc123"}`)
	id, numID, err := newTestClient(srv.URL).CreateApiInbox(context.Background(), "Lidmo WhatsApp")
	if err != nil {
		t.Fatal(err)
	}
	if id != "abc123" || numID != 9 {
		t.Errorf("got %q, %d", id, numID)
	}
	assertCommon(t, c, http.MethodPost, "/api/v1/accounts/3/inboxes")
	if c.token != "tok-secret" {
		t.Errorf("api_access_token = %q", c.token)
	}
	ch, _ := c.body["channel"].(map[string]any)
	if c.body["name"] != "Lidmo WhatsApp" || ch["type"] != "api" {
		t.Errorf("body = %v", c.body)
	}
	if _, has := ch["webhook_url"]; has {
		t.Errorf("inbox must not register its own webhook_url: %v", ch)
	}
}

func TestCreateApiInbox_MissingIdentifier(t *testing.T) {
	srv, _ := stub(t, 200, `{"id":9}`)
	if _, _, err := newTestClient(srv.URL).CreateApiInbox(context.Background(), "n"); err == nil {
		t.Fatal("want error when inbox_identifier is absent")
	}
}

func TestCreateApiInbox_MissingNumericID(t *testing.T) {
	srv, _ := stub(t, 200, `{"inbox_identifier":"abc123"}`)
	if _, _, err := newTestClient(srv.URL).CreateApiInbox(context.Background(), "n"); err == nil {
		t.Fatal("want error when id is absent")
	}
}

func TestCreateWebhook(t *testing.T) {
	srv, c := stub(t, 200, `{"id":4,"secret":"whsec"}`)
	secret, err := newTestClient(srv.URL).CreateWebhook(context.Background(), "https://x/webhooks/chatwoot")
	if err != nil {
		t.Fatal(err)
	}
	if secret != "whsec" {
		t.Errorf("secret = %q", secret)
	}
	assertCommon(t, c, http.MethodPost, "/api/v1/accounts/3/webhooks")
	if c.token != "tok-secret" || c.body["url"] != "https://x/webhooks/chatwoot" {
		t.Errorf("token=%q body=%v", c.token, c.body)
	}
	subs, _ := c.body["subscriptions"].([]any)
	if len(subs) != 1 || subs[0] != "message_created" {
		t.Errorf("subscriptions = %v", c.body["subscriptions"])
	}
}

func TestCreateWebhook_MissingSecret(t *testing.T) {
	srv, _ := stub(t, 200, `{"id":4}`)
	if _, err := newTestClient(srv.URL).CreateWebhook(context.Background(), "u"); err == nil {
		t.Fatal("want error when secret is absent")
	}
}

func TestApplicationAPICreate_Non2xx(t *testing.T) {
	srv, _ := stub(t, 401, `{"error":"x"}`)
	var he *HTTPError
	_, _, err := newTestClient(srv.URL).CreateApiInbox(context.Background(), "n")
	if !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("err = %v", err)
	}
	_, err = newTestClient(srv.URL).CreateWebhook(context.Background(), "u")
	if !errors.As(err, &he) || he.Status != 401 {
		t.Fatalf("err = %v", err)
	}
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestVerifyWebhookSignature_AcceptsValid(t *testing.T) {
	body := []byte(`{"event":"message_created"}`)
	c := newTestClient("http://x").WithWebhookSecret("whsec")
	if !c.VerifyWebhookSignature(sign("whsec", body), body) {
		t.Error("valid signature rejected")
	}
}

func TestVerifyWebhookSignature_RejectsTampered(t *testing.T) {
	body := []byte(`{"event":"message_created"}`)
	c := newTestClient("http://x").WithWebhookSecret("whsec")
	good := sign("whsec", body)
	cases := map[string]struct {
		sig  string
		body []byte
		c    *Client
	}{
		"tampered body": {good, []byte(`{"event":"evil"}`), c},
		"wrong secret":  {sign("other", body), body, c},
		"empty sig":     {"", body, c},
		"no prefix":     {strings.TrimPrefix(good, "sha256="), body, c},
		"unset secret":  {good, body, newTestClient("http://x")},
		"empty secret":  {sign("", body), body, newTestClient("http://x").WithWebhookSecret("")},
	}
	for name, tc := range cases {
		if tc.c.VerifyWebhookSignature(tc.sig, tc.body) {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVerifyWebhookSignatureAt_TimestampScheme(t *testing.T) {
	body := []byte(`{"a":1}`)
	m := hmac.New(sha256.New, []byte("whsec"))
	m.Write([]byte("1700000000." + string(body)))
	sig := "sha256=" + hex.EncodeToString(m.Sum(nil))
	c := newTestClient("http://x").WithWebhookSecret("whsec")
	if !c.VerifyWebhookSignatureAt("1700000000", sig, body) {
		t.Error("valid ts signature rejected")
	}
	if c.VerifyWebhookSignatureAt("1700000001", sig, body) || c.VerifyWebhookSignatureAt("", sig, body) {
		t.Error("wrong/empty timestamp accepted")
	}
}

func TestCaption_TruncatesTo1024Runes(t *testing.T) {
	in := strings.Repeat("é世", 700) // 1400 runes, multibyte
	got := PrepareCaption("image", "  "+in+"  ", "conv=1")
	if n := len([]rune(got)); n != whatsappCaptionLimit {
		t.Errorf("runes = %d, want %d", n, whatsappCaptionLimit)
	}
	if !strings.HasPrefix(in, got) {
		t.Error("truncation must keep a valid rune prefix")
	}
	if got := PrepareCaption("document", "  oi \n", ""); got != "oi" {
		t.Errorf("trim: %q", got)
	}
}

func TestCaption_AudioDroppedWithContentFreeLog(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(io.Discard) })
	got := PrepareCaption("audio", "segredo do cliente", "conv=7")
	if got != "" {
		t.Errorf("audio caption = %q, want empty", got)
	}
	out := buf.String()
	if !strings.Contains(out, "audio caption dropped") || !strings.Contains(out, "conv=7") || strings.Contains(out, "segredo") {
		t.Errorf("log = %q", out)
	}
	buf.Reset()
	PrepareCaption("audio", "  ", "conv=7")
	if buf.Len() != 0 {
		t.Errorf("empty audio caption must not log: %q", buf.String())
	}
}

func TestMediaKind(t *testing.T) {
	for in, want := range map[string]string{"image": "image", "audio": "audio", "video": "video", "file": "document"} {
		if got, ok := MediaKind(in); !ok || got != want {
			t.Errorf("%s = (%q,%v), want %q", in, got, ok, want)
		}
	}
	if _, ok := MediaKind("location"); ok {
		t.Error("unsupported file_type must not map")
	}
}
