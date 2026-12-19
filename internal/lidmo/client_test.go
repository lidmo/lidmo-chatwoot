package lidmo

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testKey = "lidmo_sk_test"

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, testKey, srv.Client())
}

func TestSendMessage_Text_PostsFromToTypeClientReference(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/messages" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b["channel"] != "whatsapp" || b["from"] != "111" || b["to"] != "5511" || b["type"] != "text" || b["client_reference"] != "42" {
			t.Errorf("body = %v", b)
		}
		if txt, _ := b["text"].(map[string]any); txt["body"] != "oi" {
			t.Errorf("text = %v", b["text"])
		}
		if _, ok := b["media"]; ok {
			t.Error("media must be omitted")
		}
		w.WriteHeader(202)
	})
	err := c.SendMessage(context.Background(), SendRequest{From: "111", To: "5511", Type: "text", Text: "oi", ClientReference: "42"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSendMessage_Media_PostsMediaID(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		m, _ := b["media"].(map[string]any)
		if m["kind"] != "image" || m["id"] != "mid" || m["caption"] != "cap" {
			t.Errorf("media = %v", m)
		}
		if _, ok := b["text"]; ok {
			t.Error("text must be omitted")
		}
		w.WriteHeader(202)
	})
	err := c.SendMessage(context.Background(), SendRequest{From: "1", To: "2", Type: "image", Media: &MediaRef{Kind: "image", ID: "mid", Caption: "cap"}, ClientReference: "7"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSendMessage_SuspendedTenant_ReturnsIsSuspendedTrue(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"service_suspended"}}`))
	})
	err := c.SendMessage(context.Background(), SendRequest{From: "1", To: "2", Type: "text", Text: "x"})
	if err == nil || !IsSuspended(err) {
		t.Fatalf("err = %v, want suspended", err)
	}
	if IsSuspended(nil) || IsSuspended(&HTTPError{Status: 500}) {
		t.Error("non-402 must not be suspended")
	}
}

func TestUploadMedia_SendsMultipartReturnsID(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/media" || r.URL.Query().Get("asset") != "111" {
			t.Errorf("got %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("missing auth")
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(f)
		if string(data) != "bytes" || hdr.Filename != "a.png" || hdr.Header.Get("Content-Type") != "image/png" {
			t.Errorf("file = %q %q %q", data, hdr.Filename, hdr.Header.Get("Content-Type"))
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"media-1"}`))
	})
	id, err := c.UploadMedia(context.Background(), "111", "a.png", "image/png", strings.NewReader("bytes"))
	if err != nil || id != "media-1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

func TestDownloadMedia_PrefixesRelativePath(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/media/x" || r.URL.Query().Get("asset") != "y" {
			t.Errorf("got %s", r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("missing auth")
		}
		w.Header().Set("Content-Type", "audio/ogg")
		_, _ = w.Write([]byte("DATA"))
	})
	data, ct, err := c.DownloadMedia(context.Background(), "/v1/media/x?asset=y")
	if err != nil || string(data) != "DATA" || ct != "audio/ogg" {
		t.Fatalf("data=%q ct=%q err=%v", data, ct, err)
	}
}

func TestRegisterWebhookEndpoint_PostsURLAssetsEvents_ReturnsSecret(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/webhook-endpoints" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		var b struct {
			URL      string   `json:"url"`
			Assets   []string `json:"asset_external_ids"`
			Events   []string `json:"event_types"`
			Channels []string `json:"channels"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.URL != "https://x/relay" || len(b.Assets) != 1 || b.Assets[0] != "111" || len(b.Events) != 1 || b.Events[0] != "message.received" || len(b.Channels) != 1 || b.Channels[0] != "whatsapp" {
			t.Errorf("body = %+v", b)
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"e1","signing_secret":"s3cret"}`))
	})
	sec, err := c.RegisterWebhookEndpoint(context.Background(), "https://x/relay", []string{"111"}, []string{"message.received"})
	if err != nil || sec != "s3cret" {
		t.Fatalf("sec=%q err=%v", sec, err)
	}
}

func TestVerifyRelaySignature_AcceptsValid_RejectsTamperedAndEmpty(t *testing.T) {
	body := []byte(`{"a":1}`)
	m := hmac.New(sha256.New, []byte("sec"))
	m.Write(body)
	good := "sha256=" + hex.EncodeToString(m.Sum(nil))
	if !VerifyRelaySignature("sec", good, body) {
		t.Error("valid rejected")
	}
	if VerifyRelaySignature("sec", good, []byte(`{"a":2}`)) {
		t.Error("tampered body accepted")
	}
	if VerifyRelaySignature("other", good, body) {
		t.Error("wrong secret accepted")
	}
	for _, h := range []string{"", "sha256=", "sha256=zz", strings.TrimPrefix(good, "sha256=")} {
		if VerifyRelaySignature("sec", h, body) {
			t.Errorf("accepted %q", h)
		}
	}
}
