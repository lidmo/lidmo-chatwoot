package store

import (
	"path/filepath"
	"testing"
	"time"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestInboundForwarded_IsFalseThenMarkThenIsTrue(t *testing.T) {
	s := openTemp(t)
	got, err := s.IsInboundForwarded("wamid.1")
	if err != nil || got {
		t.Fatalf("before mark: got=%v err=%v", got, err)
	}
	// A pure read must not mark.
	if got, _ := s.IsInboundForwarded("wamid.1"); got {
		t.Fatal("IsInboundForwarded must not write")
	}
	if err := s.MarkInboundForwarded("wamid.1"); err != nil {
		t.Fatalf("Mark: %v", err)
	}
	got, err = s.IsInboundForwarded("wamid.1")
	if err != nil || !got {
		t.Fatalf("after mark: got=%v err=%v", got, err)
	}
}

func TestClaimOutbound_SecondCallReturnsFalse(t *testing.T) {
	s := openTemp(t)
	first, err := s.ClaimOutbound("m1")
	if err != nil || !first {
		t.Fatalf("first: %v %v", first, err)
	}
	second, err := s.ClaimOutbound("m1")
	if err != nil || second {
		t.Fatalf("second: %v %v", second, err)
	}
}

func TestReleaseOutbound_AllowsReclaim(t *testing.T) {
	s := openTemp(t)
	if ok, _ := s.ClaimOutbound("m1"); !ok {
		t.Fatal("first claim should be true")
	}
	if err := s.ReleaseOutbound("m1"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if ok, err := s.ClaimOutbound("m1"); err != nil || !ok {
		t.Fatalf("reclaim: %v %v", ok, err)
	}
}

func TestLastInbound_RoundTrip(t *testing.T) {
	s := openTemp(t)
	if _, found, err := s.LastInbound("c1"); err != nil || found {
		t.Fatalf("missing: found=%v err=%v", found, err)
	}
	ts := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	if err := s.SetLastInbound("c1", ts); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got, found, err := s.LastInbound("c1")
	if err != nil || !found || !got.Equal(ts) {
		t.Fatalf("got=%v found=%v err=%v", got, found, err)
	}
}

func TestMarkNotePosted_OnceThenReset(t *testing.T) {
	s := openTemp(t)
	if ok, err := s.MarkNotePosted("c1"); err != nil || !ok {
		t.Fatalf("first: %v %v", ok, err)
	}
	if ok, err := s.MarkNotePosted("c1"); err != nil || ok {
		t.Fatalf("second: %v %v", ok, err)
	}
	if err := s.ResetNotePosted("c1"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if ok, err := s.MarkNotePosted("c1"); err != nil || !ok {
		t.Fatalf("after reset: %v %v", ok, err)
	}
}

func TestOutboundConversation_RoundTrip(t *testing.T) {
	s := openTemp(t)
	if _, ok, err := s.OutboundConversation("m1"); err != nil || ok {
		t.Fatalf("missing: ok=%v err=%v", ok, err)
	}
	if err := s.SetOutboundConversation("m1", "42"); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.OutboundConversation("m1")
	if err != nil || !ok || got != "42" {
		t.Fatalf("got=%q ok=%v err=%v", got, ok, err)
	}
}
