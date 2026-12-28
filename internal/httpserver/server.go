// Package httpserver exposes the signed webhook endpoints and healthz.
package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/bridge"
	"github.com/lidmo/lidmo-chatwoot/internal/config"
	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
)

const maxBody = 1 << 20 // 1 MiB

// relayDedupTTL is how long a processed relay event id is remembered. It must
// outlast the BSP's retry window, not just the signature freshness window.
const relayDedupTTL = 24 * time.Hour

// Handlers is the bridge surface the HTTP layer dispatches to
// (*bridge.Bridge satisfies it).
type Handlers interface {
	HandleReceived(ctx context.Context, d bridge.ReceivedData) error
	HandleStatus(ctx context.Context, s bridge.StatusData) error
	HandleChatwootEvent(ctx context.Context, w bridge.ChatwootWebhook) error
}

// Verifiers are the injected signature checks.
type Verifiers struct {
	// Relay checks the X-Lidmo-Signature header value against the raw body,
	// judging freshness against now.
	Relay func(sigHeader string, body []byte, now time.Time) bool
	// Chatwoot checks X-Chatwoot-Timestamp and X-Chatwoot-Signature against
	// the raw body (HMAC-SHA256 of "<timestamp>.<body>").
	Chatwoot func(timestamp, sigHeader string, body []byte) bool
}

// ReplayStore is the durable record of already processed relay event ids
// (*store.Store satisfies it).
type ReplayStore interface {
	RelayEventSeen(id string) (bool, error)
	RecordRelayEvent(id string, ttl time.Duration) error
}

type server struct {
	h  Handlers
	rs ReplayStore
	v  Verifiers
}

// New builds the HTTP handler. cfg is currently unused by the routes but kept
// for the planned signature.
//
// Ack contract (both webhooks): success, ignored event types -> 200; bad or
// missing signature -> 401 (nothing is parsed or dispatched); malformed body
// -> 400; handler error -> 500 so the sender retries (handlers are idempotent).
// Message content, secrets and signatures are never logged.
//
// Relay message.received and message.status events are deduplicated by the
// signed body id (required): an already processed id is acked with 200 without
// dispatching, and an id is recorded only after its handler succeeded.
func New(_ config.Config, h Handlers, rs ReplayStore, v Verifiers) http.Handler {
	s := &server{h: h, rs: rs, v: v}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/lidmo", s.lidmoWebhook)
	mux.HandleFunc("POST /webhooks/chatwoot", s.chatwootWebhook)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "bad request", http.StatusBadRequest)
		return nil, false
	}
	return body, true
}

func finish(w http.ResponseWriter, route string, err error) {
	if err != nil {
		log.Printf("%s: handler error: %v", route, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *server) lidmoWebhook(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	sig := r.Header.Get(lidmo.RelaySignatureHeader)
	if sig == "" || s.v.Relay == nil || !s.v.Relay(sig, body, time.Now()) {
		log.Printf("lidmo webhook: signature rejected")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var env struct {
		ID   string          `json:"id"`
		Type string          `json:"type"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch env.Type {
	case "message.received":
		var d bridge.ReceivedData
		if err := json.Unmarshal(env.Data, &d); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if d.ProviderMessageID == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.dispatchOnce(w, env.ID, func() error { return s.h.HandleReceived(r.Context(), d) })
	case "message.status":
		var d bridge.StatusData
		if err := json.Unmarshal(env.Data, &d); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.dispatchOnce(w, env.ID, func() error { return s.h.HandleStatus(r.Context(), d) })
	default:
		w.WriteHeader(http.StatusOK)
	}
}

// dispatchOnce runs dispatch unless the relay event id was already processed.
// The check and the record are not atomic: concurrent deliveries of one id can
// both dispatch, so handlers must stay idempotent.
func (s *server) dispatchOnce(w http.ResponseWriter, id string, dispatch func() error) {
	const route = "lidmo webhook"
	if id == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	seen, err := s.rs.RelayEventSeen(id)
	if err != nil {
		finish(w, route, fmt.Errorf("check relay event: %w", err))
		return
	}
	if seen {
		w.WriteHeader(http.StatusOK)
		return
	}
	// Record only on success, so the BSP retry can reprocess a failure.
	err = dispatch()
	if err == nil {
		if err = s.rs.RecordRelayEvent(id, relayDedupTTL); err != nil {
			err = fmt.Errorf("record relay event: %w", err)
		}
	}
	finish(w, route, err)
}

// cwPayload is the subset of Chatwoot's message_created webhook used here.
// message_type is a string ("incoming"/"outgoing") in webhooks but an integer
// (0/1) in REST responses; both are accepted.
type cwPayload struct {
	Event        string          `json:"event"`
	ID           int64           `json:"id"`
	MessageType  json.RawMessage `json:"message_type"`
	Private      bool            `json:"private"`
	Content      string          `json:"content"`
	Conversation struct {
		ID           int `json:"id"`
		InboxID      int `json:"inbox_id"`
		ContactInbox struct {
			SourceID string `json:"source_id"`
		} `json:"contact_inbox"`
	} `json:"conversation"`
	Inbox struct {
		ID int `json:"id"`
	} `json:"inbox"`
	Attachments []struct {
		DataURL  string `json:"data_url"`
		FileType string `json:"file_type"`
	} `json:"attachments"`
}

func messageType(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n int
	if json.Unmarshal(raw, &n) == nil {
		switch n {
		case 0:
			return "incoming"
		case 1:
			return "outgoing"
		}
	}
	return ""
}

func (s *server) chatwootWebhook(w http.ResponseWriter, r *http.Request) {
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	sig := r.Header.Get("X-Chatwoot-Signature")
	ts := r.Header.Get("X-Chatwoot-Timestamp")
	if sig == "" || s.v.Chatwoot == nil || !s.v.Chatwoot(ts, sig, body) {
		log.Printf("chatwoot webhook: signature rejected")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var p cwPayload
	if err := json.Unmarshal(body, &p); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if p.Event != "message_created" {
		w.WriteHeader(http.StatusOK)
		return
	}
	inboxID := p.Conversation.InboxID
	if inboxID == 0 {
		inboxID = p.Inbox.ID
	}
	ev := bridge.ChatwootWebhook{
		InboxID:         inboxID,
		MessageType:     messageType(p.MessageType),
		Private:         p.Private,
		Content:         p.Content,
		ConversationID:  p.Conversation.ID,
		MessageID:       strconv.FormatInt(p.ID, 10),
		ContactSourceID: p.Conversation.ContactInbox.SourceID,
	}
	if len(p.Attachments) > 0 {
		ev.Attachment = &bridge.Attachment{URL: p.Attachments[0].DataURL, FileType: p.Attachments[0].FileType}
	}
	finish(w, "chatwoot webhook", s.h.HandleChatwootEvent(r.Context(), ev))
}
