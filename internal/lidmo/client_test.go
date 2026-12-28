package lidmo

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

// Canonical cross-implementation vector shared by every Lidmo relay consumer.
const (
	vecSecret = "whsec_test_relay"
	vecT      = 1735000000
	vecBody   = `{"id":"evt_test_001","type":"message.status"}`
	vecV1     = "1a4ce459486606d12395c6a442cc8023860c93925fc978ba3198edbd93db3476"
)

func TestVerifyRelaySignature_CanonicalVector(t *testing.T) {
	m := hmac.New(sha256.New, []byte(vecSecret))
	m.Write([]byte("1735000000." + vecBody))
	if got := hex.EncodeToString(m.Sum(nil)); got != vecV1 {
		t.Fatalf("digest = %s, want %s", got, vecV1)
	}
	if !VerifyRelaySignature(vecSecret, "t=1735000000,v1="+vecV1, []byte(vecBody), time.Unix(vecT, 0)) {
		t.Fatal("canonical vector rejected")
	}
}

func TestVerifyRelaySignature_Table(t *testing.T) {
	const ts, v1 = "t=1735000000", "v1=" + vecV1
	const good = ts + "," + v1
	sign := func(rawT string) string {
		m := hmac.New(sha256.New, []byte(vecSecret))
		m.Write([]byte(rawT + "." + vecBody))
		return "t=" + rawT + ",v1=" + hex.EncodeToString(m.Sum(nil))
	}
	cases := []struct {
		name   string
		header string
		skew   int64 // now - t, in seconds
		want   bool
	}{
		{"fresh", good, 0, true},
		{"edge past", good, 300, true},
		{"edge future", good, -300, true},
		{"stale", good, 301, false},
		{"too far in the future", good, -301, false},
		{"reordered", v1 + "," + ts, 0, true},
		{"ascii spaces trimmed", " t = 1735000000 , v1 = " + vecV1 + " ", 0, true},
		{"unknown key ignored", good + ",v2=zz", 0, true},
		{"duplicate unknown key ignored", good + ",x=1,x=2", 0, true},
		{"missing header", "", 0, false},
		{"missing v1", ts, 0, false},
		{"missing t", v1, 0, false},
		{"duplicate t", ts + "," + good, 0, false},
		{"duplicate v1", good + "," + v1, 0, false},
		{"duplicate bare t", good + ",t", 0, false},
		{"leading zero t against canonical digest", "t=01735000000," + v1, 0, false},
		{"leading zero t signed as sent", sign("01735000000"), 0, true},
		{"sha256 prefix on v1", ts + ",v1=sha256=" + vecV1, 0, false},
		{"uppercase hex", ts + ",v1=" + strings.ToUpper(vecV1), 0, false},
		{"legacy format", "sha256=" + vecV1, 0, false},
		{"empty t", sign(""), 0, false},
		{"signed t", sign("+1735000000"), 0, false},
		{"trailing newline in t", sign("1735000000\n"), 0, false},
		{"tab is not trimmed", sign("\t1735000000"), 0, false},
		{"13 digit t", sign("0001735000000"), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := VerifyRelaySignature(vecSecret, tc.header, []byte(vecBody), time.Unix(vecT+tc.skew, 0))
			if got != tc.want {
				t.Errorf("header %q skew %d = %v, want %v", tc.header, tc.skew, got, tc.want)
			}
		})
	}
}

func TestVerifyRelaySignature_RejectsTamperedBodyAndBadSecret(t *testing.T) {
	header := "t=1735000000,v1=" + vecV1
	now := time.Unix(vecT, 0)
	if VerifyRelaySignature(vecSecret, header, []byte(vecBody+" "), now) {
		t.Error("tampered body accepted")
	}
	if VerifyRelaySignature("other", header, []byte(vecBody), now) {
		t.Error("wrong secret accepted")
	}
	m := hmac.New(sha256.New, nil)
	m.Write([]byte("1735000000." + vecBody))
	unkeyed := "t=1735000000,v1=" + hex.EncodeToString(m.Sum(nil))
	if VerifyRelaySignature("", unkeyed, []byte(vecBody), now) {
		t.Error("empty secret accepted")
	}
}

func TestIsSuspended_Table(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&HTTPError{Status: 402}, true},
		{&HTTPError{Status: 429}, false},
		{&HTTPError{Status: 404}, false},
		{&HTTPError{Status: 500}, false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := IsSuspended(tc.err); got != tc.want {
			t.Errorf("IsSuspended(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestDownloadMedia_RejectsOffHost_NeverLeaksKey(t *testing.T) {
	hit := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit++
		if r.Header.Get("Authorization") != "" {
			t.Errorf("Authorization leaked to off-host server")
		}
	}))
	defer other.Close()
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("base server must not be hit for %s", r.URL.String())
	})
	lookalike := strings.Replace(c.base, "http://", "http://", 1) + ".evil.example/v1/media/x"
	for _, in := range []string{
		"https://evil.example/v1/media/x",
		"//evil.com/x",
		lookalike,
		other.URL + "/v1/media/x",
		"v1/media/x",
	} {
		if _, _, err := c.DownloadMedia(context.Background(), in); err == nil {
			t.Errorf("DownloadMedia(%q) succeeded, want error", in)
		}
	}
	if hit != 0 {
		t.Errorf("off-host server hit %d times", hit)
	}
}

func TestDownloadMedia_AcceptsSameHostAbsoluteURL(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			t.Error("missing auth")
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("PNG"))
	})
	data, ct, err := c.DownloadMedia(context.Background(), c.base+"/v1/media/x")
	if err != nil || string(data) != "PNG" || ct != "image/png" {
		t.Fatalf("data=%q ct=%q err=%v", data, ct, err)
	}
}

func TestUploadMedia_RejectsOversize(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not reach server")
	})
	_, err := c.UploadMedia(context.Background(), "1", "big.bin", "application/octet-stream", io.LimitReader(zeroReader{}, maxMediaBytes+10))
	if err == nil {
		t.Fatal("want error for oversize upload")
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

func TestIsClientError_Table(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&HTTPError{Status: 400}, true},
		{&HTTPError{Status: 404}, true},
		{&HTTPError{Status: 422}, true},
		{&HTTPError{Status: 402}, true},
		{&HTTPError{Status: 408}, false},
		{&HTTPError{Status: 429}, false},
		{&HTTPError{Status: 500}, false},
		{&HTTPError{Status: 503}, false},
		{errors.New("transport"), false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := IsClientError(tc.err); got != tc.want {
			t.Errorf("IsClientError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
