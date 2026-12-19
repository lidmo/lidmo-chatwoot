package bridge

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
)

type fakeSender struct {
	sent      []lidmo.SendRequest
	sendErr   error
	uploads   []string
	uploadErr error
	upData    []byte
}

func (f *fakeSender) SendMessage(_ context.Context, r lidmo.SendRequest) error {
	f.sent = append(f.sent, r)
	return f.sendErr
}
func (f *fakeSender) UploadMedia(_ context.Context, asset, filename, _ string, data io.Reader) (string, error) {
	if f.uploadErr != nil {
		return "", f.uploadErr
	}
	f.upData, _ = io.ReadAll(data)
	f.uploads = append(f.uploads, asset+"|"+filename)
	return "media-1", nil
}

type fakeNotifier struct{ notes []string }

func (f *fakeNotifier) CreateSystemNote(_ context.Context, convID int, content string) error {
	f.notes = append(f.notes, strconv.Itoa(convID)+":"+content)
	return nil
}

type fakeAtt struct {
	data []byte
	name string
	ct   string
	err  error
}

func (f *fakeAtt) DownloadAttachment(_ context.Context, _ string) ([]byte, string, string, error) {
	return f.data, f.name, f.ct, f.err
}

type fakeOutStore struct {
	claimed  map[string]bool
	released []string
	last     time.Time
	hasLast  bool
	noted    map[string]bool
	convRefs map[string]string
}

func newOutStore() *fakeOutStore {
	return &fakeOutStore{claimed: map[string]bool{}, noted: map[string]bool{}, convRefs: map[string]string{}}
}
func (s *fakeOutStore) ClaimOutbound(id string) (bool, error) {
	if s.claimed[id] {
		return false, nil
	}
	s.claimed[id] = true
	return true, nil
}
func (s *fakeOutStore) ReleaseOutbound(id string) error {
	s.released = append(s.released, id)
	delete(s.claimed, id)
	return nil
}
func (s *fakeOutStore) LastInbound(string) (time.Time, bool, error) { return s.last, s.hasLast, nil }
func (s *fakeOutStore) MarkNotePosted(k string) (bool, error) {
	if s.noted[k] {
		return false, nil
	}
	s.noted[k] = true
	return true, nil
}

func (s *fakeOutStore) SetOutboundConversation(ref, key string) error {
	s.convRefs[ref] = key
	return nil
}
func (s *fakeOutStore) OutboundConversation(ref string) (string, bool, error) {
	k, ok := s.convRefs[ref]
	return k, ok, nil
}

const tenantInbox = 5

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func newOut(snd *fakeSender, st *fakeOutStore) (*Bridge, *fakeNotifier, *fakeAtt) {
	n, a := &fakeNotifier{}, &fakeAtt{}
	b := NewBridge(nil, nil, nil).WithOutbound(snd, n, a, st, "asset-1", tenantInbox)
	b.now = func() time.Time { return t0 }
	return b, n, a
}

func outWebhook() ChatwootWebhook {
	return ChatwootWebhook{MessageType: "outgoing", Content: "oi", InboxID: tenantInbox, ConversationID: 42, MessageID: "m1", ContactSourceID: "5511999"}
}

func TestHandleChatwootEvent_IgnoresIncomingAndPrivate(t *testing.T) {
	snd := &fakeSender{}
	b, _, _ := newOut(snd, newOutStore())
	w := outWebhook()
	w.MessageType = "incoming"
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	w = outWebhook()
	w.Private = true
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(snd.sent) != 0 {
		t.Fatalf("sent %d", len(snd.sent))
	}
}

func TestHandleChatwootEvent_IgnoresOtherInbox(t *testing.T) {
	snd := &fakeSender{}
	st := newOutStore()
	b, n, _ := newOut(snd, st)
	for _, other := range []int{0, tenantInbox + 1} {
		w := outWebhook()
		w.InboxID = other
		if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
			t.Fatal(err)
		}
	}
	if len(snd.sent) != 0 || len(snd.uploads) != 0 || len(n.notes) != 0 {
		t.Fatalf("other inbox must not send/upload/note")
	}
	if len(st.claimed) != 0 {
		t.Fatalf("other inbox must not claim: %v", st.claimed)
	}
}

func TestHandleChatwootEvent_Text_SendsWithClientReference(t *testing.T) {
	snd := &fakeSender{}
	b, _, _ := newOut(snd, newOutStore())
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatal(err)
	}
	if len(snd.sent) != 1 {
		t.Fatalf("sent %d", len(snd.sent))
	}
	r := snd.sent[0]
	if r.ClientReference != "m1" || r.Type != "text" || r.Text != "oi" || r.To != "5511999" || r.From != "asset-1" {
		t.Fatalf("bad req %+v", r)
	}
}

func TestHandleChatwootEvent_DuplicateMessageID_SendsOnce(t *testing.T) {
	snd := &fakeSender{}
	b, _, _ := newOut(snd, newOutStore())
	for i := 0; i < 2; i++ {
		if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
			t.Fatal(err)
		}
	}
	if len(snd.sent) != 1 {
		t.Fatalf("sent %d", len(snd.sent))
	}
}

func TestHandleChatwootEvent_Media_DownloadsFromChatwootUploadsToLidmoSendsByID(t *testing.T) {
	snd := &fakeSender{}
	b, _, att := newOut(snd, newOutStore())
	att.data, att.name, att.ct = []byte("IMG"), "a.png", "image/png"
	w := outWebhook()
	w.Attachment = &Attachment{URL: "http://cw/a.png", FileType: "image"}
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(snd.uploads) != 1 || snd.uploads[0] != "asset-1|a.png" || string(snd.upData) != "IMG" {
		t.Fatalf("uploads %v", snd.uploads)
	}
	r := snd.sent[0]
	if r.Type != "image" || r.Media == nil || r.Media.ID != "media-1" || r.Media.Kind != "image" || r.Media.Caption != "oi" || r.Media.Filename != "a.png" {
		t.Fatalf("bad req %+v %+v", r, r.Media)
	}
}

func TestHandleChatwootEvent_UnsupportedMediaType_SendsText(t *testing.T) {
	snd := &fakeSender{}
	b, _, _ := newOut(snd, newOutStore())
	w := outWebhook()
	w.Attachment = &Attachment{URL: "http://cw/x", FileType: "location"}
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(snd.uploads) != 0 || snd.sent[0].Type != "text" || snd.sent[0].Text != "oi" || snd.sent[0].Media != nil {
		t.Fatalf("bad %+v", snd.sent[0])
	}
}

func TestHandleChatwootEvent_Over24h_PostsNoteOnceBeforeSend(t *testing.T) {
	snd := &fakeSender{}
	st := newOutStore()
	st.last, st.hasLast = t0.Add(-25*time.Hour), true
	b, n, _ := newOut(snd, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatal(err)
	}
	w := outWebhook()
	w.MessageID = "m2"
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(n.notes) != 1 {
		t.Fatalf("notes %v", n.notes)
	}
	if len(snd.sent) != 2 {
		t.Fatalf("sent %d", len(snd.sent))
	}
}

func TestHandleChatwootEvent_Within24h_NoNote(t *testing.T) {
	snd := &fakeSender{}
	st := newOutStore()
	st.last, st.hasLast = t0.Add(-23*time.Hour), true
	b, n, _ := newOut(snd, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatal(err)
	}
	if len(n.notes) != 0 || len(snd.sent) != 1 {
		t.Fatalf("notes %v sent %d", n.notes, len(snd.sent))
	}
}

func TestHandleChatwootEvent_SuspendedTenant_KeepsClaimReturnsNilNoRetryLoop(t *testing.T) {
	snd := &fakeSender{sendErr: &lidmo.HTTPError{Status: 402}}
	st := newOutStore()
	b, _, _ := newOut(snd, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatalf("want nil, got %v", err)
	}
	if len(st.released) != 0 || !st.claimed["m1"] {
		t.Fatal("claim must be kept")
	}
	_ = b.HandleChatwootEvent(context.Background(), outWebhook())
	if len(snd.sent) != 1 {
		t.Fatalf("retried: %d", len(snd.sent))
	}
}

func TestHandleChatwootEvent_TransientSendError_ReleasesClaimReturnsError(t *testing.T) {
	snd := &fakeSender{sendErr: errors.New("boom")}
	st := newOutStore()
	b, _, _ := newOut(snd, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err == nil {
		t.Fatal("want error")
	}
	if len(st.released) != 1 || st.released[0] != "m1" {
		t.Fatalf("released %v", st.released)
	}
}

func TestHandleChatwootEvent_AudioAttachment_DropsCaption(t *testing.T) {
	snd := &fakeSender{}
	b, _, att := newOut(snd, newOutStore())
	att.data, att.name, att.ct = []byte("A"), "a.ogg", "audio/ogg"
	w := outWebhook()
	w.Attachment = &Attachment{URL: "http://cw/a.ogg", FileType: "audio"}
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(snd.sent) != 1 || snd.sent[0].Media == nil || snd.sent[0].Media.Caption != "" {
		t.Fatalf("audio caption must be empty: %+v", snd.sent)
	}
}

func TestHandleChatwootEvent_LongImageCaption_Truncated(t *testing.T) {
	snd := &fakeSender{}
	b, _, att := newOut(snd, newOutStore())
	att.data, att.name, att.ct = []byte("I"), "a.png", "image/png"
	w := outWebhook()
	w.Content = strings.Repeat("é", 2000)
	w.Attachment = &Attachment{URL: "http://cw/a.png", FileType: "image"}
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if got := len([]rune(snd.sent[0].Media.Caption)); got != 1024 {
		t.Fatalf("caption runes = %d, want 1024", got)
	}
}

func TestHandleChatwootEvent_Terminal4xxSend_KeepsClaimReturnsNil(t *testing.T) {
	snd := &fakeSender{sendErr: &lidmo.HTTPError{Status: 422}}
	st := newOutStore()
	b, _, _ := newOut(snd, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatalf("want nil, got %v", err)
	}
	if len(st.released) != 0 || !st.claimed["m1"] {
		t.Fatal("claim must be kept")
	}
	_ = b.HandleChatwootEvent(context.Background(), outWebhook())
	if len(snd.sent) != 1 {
		t.Fatalf("re-sent on redelivery: %d", len(snd.sent))
	}
}

func TestHandleChatwootEvent_Terminal4xxUpload_KeepsClaimReturnsNil(t *testing.T) {
	snd := &fakeSender{uploadErr: &lidmo.HTTPError{Status: 400}}
	st := newOutStore()
	b, _, att := newOut(snd, st)
	att.data, att.name, att.ct = []byte("I"), "a.png", "image/png"
	w := outWebhook()
	w.Attachment = &Attachment{URL: "http://cw/a.png", FileType: "image"}
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatalf("want nil, got %v", err)
	}
	if len(st.released) != 0 || len(snd.sent) != 0 {
		t.Fatal("terminal upload error must keep claim and not send")
	}
}

func TestHandleChatwootEvent_5xxAnd429Send_ReleaseAndError(t *testing.T) {
	for _, code := range []int{500, 429, 408} {
		snd := &fakeSender{sendErr: &lidmo.HTTPError{Status: code}}
		st := newOutStore()
		b, _, _ := newOut(snd, st)
		if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err == nil {
			t.Fatalf("%d: want error", code)
		}
		if len(st.released) != 1 {
			t.Fatalf("%d: released %v", code, st.released)
		}
	}
}

func TestHandleChatwootEvent_LongText_TruncatedTo4096Runes(t *testing.T) {
	snd := &fakeSender{}
	b, _, _ := newOut(snd, newOutStore())
	w := outWebhook()
	w.Content = strings.Repeat("é", 5000)
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if got := len([]rune(snd.sent[0].Text)); got != 4096 {
		t.Fatalf("text runes = %d, want 4096", got)
	}
}

func TestHandleChatwootEvent_ZeroTenantInbox_IgnoresEverything(t *testing.T) {
	snd := &fakeSender{}
	st := newOutStore()
	b := NewBridge(nil, nil, nil).WithOutbound(snd, &fakeNotifier{}, &fakeAtt{}, st, "asset-1", 0)
	w := outWebhook()
	w.InboxID = 0
	if err := b.HandleChatwootEvent(context.Background(), w); err != nil {
		t.Fatal(err)
	}
	if len(snd.sent) != 0 || len(st.claimed) != 0 {
		t.Fatal("tenantInbox=0 must ignore all events")
	}
}
