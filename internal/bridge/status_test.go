package bridge

import (
	"context"
	"testing"
)

func TestHandleStatus_Failed131047_ReinforcesNoteOncePerConversation(t *testing.T) {
	st := newOutStore()
	st.convRefs["m1"] = "42"
	b, n, _ := newOut(&fakeSender{}, st)
	sd := StatusData{ProviderMessageID: "p1", Status: "failed", ErrorCode: "131047", ClientReference: "m1"}
	for i := 0; i < 2; i++ {
		if err := b.HandleStatus(context.Background(), sd); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.notes) != 1 {
		t.Fatalf("notes = %v, want exactly 1", n.notes)
	}
}

func TestHandleStatus_OtherStatus_NoNote(t *testing.T) {
	st := newOutStore()
	st.convRefs["m1"] = "42"
	b, n, _ := newOut(&fakeSender{}, st)
	for _, sd := range []StatusData{
		{Status: "delivered", ClientReference: "m1"},
		{Status: "read", ClientReference: "m1"},
		{Status: "sent", ClientReference: "m1"},
		{Status: "failed", ErrorCode: "131026", ClientReference: "m1"},
		{Status: "failed", ErrorCode: "131047", ClientReference: "unknown"},
	} {
		if err := b.HandleStatus(context.Background(), sd); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.notes) != 0 {
		t.Fatalf("notes = %v", n.notes)
	}
}

func TestSend_Success_RecordsOutboundConversation(t *testing.T) {
	st := newOutStore()
	b, _, _ := newOut(&fakeSender{}, st)
	if err := b.HandleChatwootEvent(context.Background(), outWebhook()); err != nil {
		t.Fatal(err)
	}
	if st.convRefs["m1"] != "42" {
		t.Fatalf("convRefs = %v", st.convRefs)
	}
}
