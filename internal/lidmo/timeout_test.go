package lidmo

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSendMessage_JSONCallHasFlatTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer srv.Close()
	old := jsonTimeout
	jsonTimeout = 100 * time.Millisecond
	defer func() { jsonTimeout = old }()
	c := NewClient(srv.URL, "k", &http.Client{})
	start := time.Now()
	err := c.SendMessage(context.Background(), SendRequest{From: "1", To: "2", Type: "text", Text: "x"})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("expected quick timeout, err=%v", err)
	}
}
