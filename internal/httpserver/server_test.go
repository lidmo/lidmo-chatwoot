package httpserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/bridge"
	"github.com/lidmo/lidmo-chatwoot/internal/config"
	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
	"github.com/lidmo/lidmo-chatwoot/internal/store"
)

type fakeBridge struct {
	received []bridge.ReceivedData
	status   []bridge.StatusData
	cw       []bridge.ChatwootWebhook
	err      error
}

func (f *fakeBridge) HandleReceived(_ context.Context, d bridge.ReceivedData) error {
	f.received = append(f.received, d)
	return f.err
}
func (f *fakeBridge) HandleStatus(_ context.Context, s bridge.StatusData) error {
	f.status = append(f.status, s)
	return f.err
}
func (f *fakeBridge) HandleChatwootEvent(_ context.Context, w bridge.ChatwootWebhook) error {
	f.cw = append(f.cw, w)
	return f.err
}

func tempStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func vers(relay, cw bool) Verifiers {
	return Verifiers{
		Relay:    func(string, []byte, time.Time) bool { return relay },
		Chatwoot: func(string, string, []byte) bool { return cw },
	}
}

func post(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("X-Lidmo-Signature", "t=1700000000,v1=ab")
	req.Header.Set("X-Chatwoot-Signature", "sha256=ab")
	req.Header.Set("X-Chatwoot-Timestamp", "1700000000")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const receivedBody = `{"id":"e1","type":"message.received","data":{"provider_message_id":"wamid.1","from":"5511999","to":"123","type":"text","text":"oi","contact_name":"Ana","timestamp":"2026-12-20T10:00:00Z"}}`
const statusBody = `{"id":"e2","type":"message.status","data":{"provider_message_id":"wamid.2","status":"failed","error_code":"131047","client_reference":"42"}}`
const cwBody = `{"event":"message_created","id":42,"message_type":"outgoing","private":false,"content":"ola","conversation":{"id":7,"inbox_id":5,"contact_inbox":{"source_id":"5511999"}},"attachments":[{"data_url":"https://x/y.png","file_type":"image"}]}`

func TestLidmoWebhook_BadSignature_401_NoBridgeCall(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(false, true)), "/webhooks/lidmo", receivedBody)
	if rec.Code != 401 || len(fb.received) != 0 {
		t.Fatalf("code=%d calls=%d", rec.Code, len(fb.received))
	}
}

func TestLidmoWebhook_MessageReceived_DispatchesToInbound(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/lidmo", receivedBody)
	if rec.Code != 200 || len(fb.received) != 1 || fb.received[0].ProviderMessageID != "wamid.1" || fb.received[0].Text != "oi" {
		t.Fatalf("code=%d got=%+v", rec.Code, fb.received)
	}
}

func TestLidmoWebhook_MessageStatus_DispatchesToStatus(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/lidmo", statusBody)
	if rec.Code != 200 || len(fb.status) != 1 || fb.status[0].ErrorCode != "131047" || fb.status[0].ClientReference != "42" {
		t.Fatalf("code=%d got=%+v", rec.Code, fb.status)
	}
}

func TestLidmoWebhook_UnknownType_Acked(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/lidmo", `{"id":"x","type":"other","data":{}}`)
	if rec.Code != 200 || len(fb.received)+len(fb.status) != 0 {
		t.Fatalf("code=%d", rec.Code)
	}
}

func TestChatwootWebhook_BadSignature_401_NoBridgeCall(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, false)), "/webhooks/chatwoot", cwBody)
	if rec.Code != 401 || len(fb.cw) != 0 {
		t.Fatalf("code=%d calls=%d", rec.Code, len(fb.cw))
	}
}

func TestChatwootWebhook_MessageCreated_DispatchesToOutbound(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/chatwoot", cwBody)
	if rec.Code != 200 || len(fb.cw) != 1 {
		t.Fatalf("code=%d calls=%d", rec.Code, len(fb.cw))
	}
	w := fb.cw[0]
	if w.MessageType != "outgoing" || w.Private || w.Content != "ola" || w.ConversationID != 7 ||
		w.MessageID != "42" || w.InboxID != 5 || w.ContactSourceID != "5511999" ||
		w.Attachment == nil || w.Attachment.URL != "https://x/y.png" || w.Attachment.FileType != "image" {
		t.Fatalf("mapping: %+v", w)
	}
}

func TestChatwootWebhook_InboxID_FallsBackToTopLevelInbox(t *testing.T) {
	fb := &fakeBridge{}
	body := `{"event":"message_created","id":1,"message_type":"outgoing","inbox":{"id":9},"conversation":{"id":7,"contact_inbox":{"source_id":"x"}}}`
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/chatwoot", body)
	if rec.Code != 200 || len(fb.cw) != 1 || fb.cw[0].InboxID != 9 {
		t.Fatalf("code=%d calls=%+v", rec.Code, fb.cw)
	}
}

func TestChatwootWebhook_NonMessageCreated_Acked(t *testing.T) {
	fb := &fakeBridge{}
	rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/chatwoot", `{"event":"conversation_updated"}`)
	if rec.Code != 200 || len(fb.cw) != 0 {
		t.Fatalf("code=%d calls=%d", rec.Code, len(fb.cw))
	}
}

func TestHealthz_200(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	New(config.Config{}, &fakeBridge{}, tempStore(t), vers(false, false)).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("code=%d", rec.Code)
	}
}

func TestWebhook_Returns5xxWhenBridgeErrors(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/webhooks/lidmo", receivedBody}, {"/webhooks/lidmo", statusBody}, {"/webhooks/chatwoot", cwBody},
	} {
		fb := &fakeBridge{err: errors.New("boom")}
		rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), tc.path, tc.body)
		if rec.Code < 500 {
			t.Fatalf("%s: code=%d want 5xx", tc.path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "boom") {
			t.Fatal("error detail leaked")
		}
	}
}

func TestLidmoWebhook_MessageReceived_EmptyProviderID_400(t *testing.T) {
	for _, body := range []string{
		`{"id":"e","type":"message.received","data":null}`,
		`{"id":"e","type":"message.received","data":{"from":"5511"}}`,
	} {
		fb := &fakeBridge{}
		rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/lidmo", body)
		if rec.Code != 400 || len(fb.received) != 0 {
			t.Fatalf("code=%d calls=%d", rec.Code, len(fb.received))
		}
	}
}

// Real verifier behind the handler: only the timestamp-bound header is
// accepted, with no fallback to the legacy body-only one (anti-downgrade).
func TestLidmoWebhook_SignatureScheme(t *testing.T) {
	const secret = "whsec_test_relay"
	mac := func(msg string) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(msg))
		return hex.EncodeToString(m.Sum(nil))
	}
	signed := func(at time.Time) string {
		ts := strconv.FormatInt(at.Unix(), 10)
		return "t=" + ts + ",v1=" + mac(ts+"."+receivedBody)
	}
	legacy := "sha256=" + mac(receivedBody)

	for _, tc := range []struct {
		name    string
		headers map[string]string
		code    int
	}{
		{"timestamp-bound", map[string]string{"X-Lidmo-Signature": signed(time.Now())}, 200},
		{"stale", map[string]string{"X-Lidmo-Signature": signed(time.Now().Add(-10 * time.Minute))}, 401},
		{"legacy header only", map[string]string{"X-Lidmo-Signature-256": legacy}, 401},
		{"legacy value in new header", map[string]string{"X-Lidmo-Signature": legacy}, 401},
		{"new value in legacy header", map[string]string{"X-Lidmo-Signature-256": signed(time.Now())}, 401},
		{"unsigned", nil, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fb := &fakeBridge{}
			h := New(config.Config{}, fb, tempStore(t), Verifiers{
				Relay: func(sig string, body []byte, now time.Time) bool {
					return lidmo.VerifyRelaySignature(secret, sig, body, now)
				},
			})
			req := httptest.NewRequest(http.MethodPost, "/webhooks/lidmo", strings.NewReader(receivedBody))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			wantCalls := 0
			if tc.code == 200 {
				wantCalls = 1
			}
			if rec.Code != tc.code || len(fb.received) != wantCalls {
				t.Fatalf("code=%d calls=%d want code=%d calls=%d", rec.Code, len(fb.received), tc.code, wantCalls)
			}
		})
	}
}

// A replay is the same body re-signed with a fresh t, so it passes the real
// signature check and must be stopped by the id dedup.
func TestLidmoWebhook_ReplayWithFreshSignature_NotRedispatched(t *testing.T) {
	const secret = "whsec_test_relay"
	for _, body := range []string{receivedBody, statusBody} {
		fb := &fakeBridge{}
		st := tempStore(t)
		h := New(config.Config{}, fb, st, Verifiers{
			Relay: func(sig string, b []byte, now time.Time) bool {
				return lidmo.VerifyRelaySignature(secret, sig, b, now)
			},
		})
		for _, age := range []time.Duration{time.Minute, 0} {
			ts := strconv.FormatInt(time.Now().Add(-age).Unix(), 10)
			m := hmac.New(sha256.New, []byte(secret))
			m.Write([]byte(ts + "." + body))
			req := httptest.NewRequest(http.MethodPost, "/webhooks/lidmo", strings.NewReader(body))
			req.Header.Set("X-Lidmo-Signature", "t="+ts+",v1="+hex.EncodeToString(m.Sum(nil)))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Fatalf("code=%d", rec.Code)
			}
		}
		if calls := len(fb.received) + len(fb.status); calls != 1 {
			t.Fatalf("dispatch calls=%d want 1 for %s", calls, body)
		}
	}
}

func TestLidmoWebhook_EmptyEventID_400(t *testing.T) {
	for _, body := range []string{
		`{"type":"message.received","data":{"provider_message_id":"wamid.1"}}`,
		`{"id":"","type":"message.status","data":{"provider_message_id":"wamid.2","status":"failed"}}`,
	} {
		fb := &fakeBridge{}
		rec := post(New(config.Config{}, fb, tempStore(t), vers(true, true)), "/webhooks/lidmo", body)
		if rec.Code != 400 || len(fb.received)+len(fb.status) != 0 {
			t.Fatalf("code=%d for %s", rec.Code, body)
		}
	}
}

func TestLidmoWebhook_FailedDispatch_NotRecorded_RetryReprocesses(t *testing.T) {
	for _, tc := range []struct{ id, body string }{{"e1", receivedBody}, {"e2", statusBody}} {
		fb := &fakeBridge{err: errors.New("boom")}
		st := tempStore(t)
		h := New(config.Config{}, fb, st, vers(true, true))
		if rec := post(h, "/webhooks/lidmo", tc.body); rec.Code != 500 {
			t.Fatalf("code=%d", rec.Code)
		}
		if seen, err := st.RelayEventSeen(tc.id); err != nil || seen {
			t.Fatalf("failed dispatch recorded: seen=%v err=%v", seen, err)
		}
		fb.err = nil
		if rec := post(h, "/webhooks/lidmo", tc.body); rec.Code != 200 {
			t.Fatalf("retry code=%d", rec.Code)
		}
		if calls := len(fb.received) + len(fb.status); calls != 2 {
			t.Fatalf("dispatch calls=%d want 2", calls)
		}
		if seen, err := st.RelayEventSeen(tc.id); err != nil || !seen {
			t.Fatalf("success not recorded: seen=%v err=%v", seen, err)
		}
	}
}

// Account-level alerts carry non-unique ids: acked, never recorded.
func TestLidmoWebhook_AlertType_AckedAndNotRecorded(t *testing.T) {
	fb := &fakeBridge{}
	st := tempStore(t)
	h := New(config.Config{}, fb, st, vers(true, true))
	for range 2 {
		if rec := post(h, "/webhooks/lidmo", `{"id":"alert-1","type":"quality.alert","data":{}}`); rec.Code != 200 {
			t.Fatalf("code=%d", rec.Code)
		}
	}
	if seen, err := st.RelayEventSeen("alert-1"); err != nil || seen {
		t.Fatalf("alert recorded: seen=%v err=%v", seen, err)
	}
}

type brokenReplayStore struct{ seenErr, recordErr error }

func (b brokenReplayStore) RelayEventSeen(string) (bool, error)          { return false, b.seenErr }
func (b brokenReplayStore) RecordRelayEvent(string, time.Duration) error { return b.recordErr }

func TestLidmoWebhook_DedupStoreError_500(t *testing.T) {
	for _, tc := range []struct {
		rs    brokenReplayStore
		calls int
	}{
		{brokenReplayStore{seenErr: errors.New("disk")}, 0},
		{brokenReplayStore{recordErr: errors.New("disk")}, 1},
	} {
		fb := &fakeBridge{}
		rec := post(New(config.Config{}, fb, tc.rs, vers(true, true)), "/webhooks/lidmo", receivedBody)
		if rec.Code != 500 || len(fb.received) != tc.calls {
			t.Fatalf("code=%d calls=%d want 500/%d", rec.Code, len(fb.received), tc.calls)
		}
	}
}
