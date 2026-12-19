package main

import (
	"context"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/config"
)

func TestRun_HealthzResponds(t *testing.T) {
	cfg := config.Config{
		LidmoBaseURL: "https://lidmo.invalid", LidmoAPIKey: "k", LidmoAssetFrom: "123",
		LidmoWebhookSecret: "s1", ChatwootBaseURL: "https://cw.invalid", ChatwootAccountID: 1,
		ChatwootInboxID: "inbox", ChatwootInboxNumericID: 5, ChatwootAPIToken: "t", ChatwootWebhookSecret: "s2",
		PublicBaseURL: "https://pub.invalid", Port: 0,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, filepath.Join(t.TempDir(), "s.db"), ln) }()

	var status int
	for i := 0; i < 50; i++ {
		resp, err := http.Get("http://" + ln.Addr().String() + "/healthz")
		if err == nil {
			status = resp.StatusCode
			resp.Body.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != http.StatusOK {
		t.Fatalf("healthz status = %d", status)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after shutdown")
	}
}

func TestChatwootTimestampFresh(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := map[string]bool{
		"1700000000": true, "1700000299": true, "1699999701": true,
		"1700000301": false, "1699999699": false, "abc": false, "": false,
	}
	for ts, want := range cases {
		if got := timestampFresh(ts, now); got != want {
			t.Errorf("timestampFresh(%q) = %v, want %v", ts, got, want)
		}
	}
}
