package bridge

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/chatwoot"
)

type fakeCW struct {
	upsertErr, convErr, msgErr, attErr error
	msgs                               []string
	msgEcho                            []string
	atts                               []string
	attData                            []byte
	attType                            string
	attEcho                            string
}

func (f *fakeCW) UpsertContact(_ context.Context, id, name string) (string, error) {
	return "src-" + id, f.upsertErr
}
func (f *fakeCW) EnsureConversation(_ context.Context, _ string) (int, error) { return 42, f.convErr }
func (f *fakeCW) CreateIncomingMessage(_ context.Context, _ string, _ int, content, echo string) error {
	if f.msgErr != nil {
		return f.msgErr
	}
	f.msgs = append(f.msgs, content)
	f.msgEcho = append(f.msgEcho, echo)
	return nil
}
func (f *fakeCW) CreateIncomingMessageWithAttachment(_ context.Context, _ string, _ int, caption, _ string, data io.Reader, ct, echo string) error {
	if f.attErr != nil {
		return f.attErr
	}
	f.atts = append(f.atts, caption)
	f.attData, _ = io.ReadAll(data)
	f.attType, f.attEcho = ct, echo
	return nil
}

type fakeDL struct {
	data []byte
	ct   string
	err  error
}

func (f *fakeDL) DownloadMedia(_ context.Context, _ string) ([]byte, string, error) {
	return f.data, f.ct, f.err
}

type fakeStore struct {
	forwarded map[string]bool
	lastKey   string
	lastTS    time.Time
	resetKey  string
}

func newStore() *fakeStore                                      { return &fakeStore{forwarded: map[string]bool{}} }
func (s *fakeStore) IsInboundForwarded(id string) (bool, error) { return s.forwarded[id], nil }
func (s *fakeStore) MarkInboundForwarded(id string) error       { s.forwarded[id] = true; return nil }
func (s *fakeStore) SetLastInbound(k string, ts time.Time) error {
	s.lastKey, s.lastTS = k, ts
	return nil
}
func (s *fakeStore) ResetNotePosted(k string) error { s.resetKey = k; return nil }

func setup() (*Bridge, *fakeCW, *fakeDL, *fakeStore) {
	cw, dl, st := &fakeCW{}, &fakeDL{}, newStore()
	return NewBridge(cw, dl, st), cw, dl, st
}

var ts = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func text(id string) ReceivedData {
	return ReceivedData{ProviderMessageID: id, From: "5511", Type: "text", Text: "oi", ContactName: "Ana", Timestamp: ts}
}

func TestHandleReceived_Text_CreatesContactConversationMessage(t *testing.T) {
	b, cw, _, st := setup()
	if err := b.HandleReceived(context.Background(), text("m1")); err != nil {
		t.Fatal(err)
	}
	if len(cw.msgs) != 1 || cw.msgs[0] != "oi" || cw.msgEcho[0] != "m1" {
		t.Fatalf("msgs=%v echo=%v", cw.msgs, cw.msgEcho)
	}
	if !st.forwarded["m1"] {
		t.Fatal("not marked")
	}
}

func TestHandleReceived_DuplicateProviderID_CreatesMessageOnce(t *testing.T) {
	b, cw, _, _ := setup()
	for i := 0; i < 2; i++ {
		if err := b.HandleReceived(context.Background(), text("m1")); err != nil {
			t.Fatal(err)
		}
	}
	if len(cw.msgs) != 1 {
		t.Fatalf("got %d", len(cw.msgs))
	}
}

func media() ReceivedData {
	d := text("m2")
	d.Type, d.Text, d.MediaURL, d.Caption = "image", "", "/v1/media/x", "foto"
	return d
}

func TestHandleReceived_Media_DownloadsAndUploadsAttachment(t *testing.T) {
	b, cw, dl, st := setup()
	dl.data, dl.ct = []byte("PNG"), "image/png"
	if err := b.HandleReceived(context.Background(), media()); err != nil {
		t.Fatal(err)
	}
	if len(cw.atts) != 1 || cw.atts[0] != "foto" || string(cw.attData) != "PNG" || cw.attType != "image/png" || cw.attEcho != "m2" {
		t.Fatalf("%+v", cw)
	}
	if !st.forwarded["m2"] {
		t.Fatal("not marked")
	}
}

func TestHandleReceived_MediaDownloadFails_FallsBackToTextAndRecords(t *testing.T) {
	b, cw, dl, st := setup()
	dl.err = errors.New("boom")
	if err := b.HandleReceived(context.Background(), media()); err != nil {
		t.Fatal(err)
	}
	if len(cw.msgs) != 1 || cw.msgs[0] != "[mídia não suportada] foto" || cw.msgEcho[0] != "m2" {
		t.Fatalf("%v", cw.msgs)
	}
	if !st.forwarded["m2"] {
		t.Fatal("not marked")
	}
}

func TestHandleReceived_ChatwootTerminal4xxOnAttachment_FallsBackToText(t *testing.T) {
	b, cw, dl, st := setup()
	dl.data, dl.ct = []byte("x"), "image/png"
	cw.attErr = &chatwoot.HTTPError{Status: 422}
	if err := b.HandleReceived(context.Background(), media()); err != nil {
		t.Fatal(err)
	}
	if len(cw.msgs) != 1 || cw.msgs[0] != "[mídia não suportada] foto" || !st.forwarded["m2"] {
		t.Fatalf("%v", cw.msgs)
	}
}

func TestHandleReceived_RecordsForwardedOnlyAfterChatwootAccepts(t *testing.T) {
	b, cw, _, st := setup()
	cw.msgErr = &chatwoot.HTTPError{Status: 503}
	if err := b.HandleReceived(context.Background(), text("m1")); err == nil {
		t.Fatal("want error")
	}
	if st.forwarded["m1"] || st.lastKey != "" || st.resetKey != "" {
		t.Fatal("state recorded despite failure")
	}
	cw.msgErr = nil
	if err := b.HandleReceived(context.Background(), text("m1")); err != nil {
		t.Fatal(err)
	}
	if len(cw.msgs) != 1 || !st.forwarded["m1"] {
		t.Fatal("retry did not deliver")
	}
}

func TestHandleReceived_NonTerminalAttachmentErrorIsReturned(t *testing.T) {
	b, cw, dl, st := setup()
	dl.data, dl.ct = []byte("x"), "image/png"
	cw.attErr = &chatwoot.HTTPError{Status: 502}
	if err := b.HandleReceived(context.Background(), media()); err == nil {
		t.Fatal("want error")
	}
	if st.forwarded["m2"] || len(cw.msgs) != 0 {
		t.Fatal("must not fall back or mark")
	}
}

func TestHandleReceived_SetsLastInboundAndResetsNote(t *testing.T) {
	b, _, _, st := setup()
	if err := b.HandleReceived(context.Background(), text("m1")); err != nil {
		t.Fatal(err)
	}
	if st.lastKey != "42" || !st.lastTS.Equal(ts) || st.resetKey != "42" {
		t.Fatalf("%+v", st)
	}
}

func TestHandleReceived_SkipsReactionAndSystem(t *testing.T) {
	for _, typ := range []string{"reaction", "system"} {
		b, cw, _, st := setup()
		d := text("m1")
		d.Type = typ
		if err := b.HandleReceived(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		if len(cw.msgs) != 0 || st.forwarded["m1"] {
			t.Fatalf("%s not skipped", typ)
		}
	}
}

func TestHandleReceived_StructuredTypeWithoutText_PostsPlaceholder(t *testing.T) {
	b, cw, _, st := setup()
	d := ReceivedData{ProviderMessageID: "wamid.loc", From: "5511", Type: "location", ContactName: "Ana", Timestamp: ts}
	if err := b.HandleReceived(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if len(cw.msgs) != 1 || cw.msgs[0] == "" || !strings.Contains(cw.msgs[0], "location") {
		t.Fatalf("want descriptive placeholder, got %q", cw.msgs)
	}
	if !st.forwarded["wamid.loc"] {
		t.Fatal("must be marked forwarded after chatwoot accepted")
	}
}
