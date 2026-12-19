package bridge

import (
	"context"
	"fmt"
	"strconv"
)

const (
	errOutsideWindow = "131047"
	statusFailed     = "failed"
	failedWindowNote = "<fora da janela de 24h; a mensagem falhou (131047) — só um template reabre a conversa>"
)

// StatusData is the message.status envelope Data payload emitted by the relay.
type StatusData struct {
	ProviderMessageID string `json:"provider_message_id"`
	Status            string `json:"status"`
	ErrorCode         string `json:"error_code,omitempty"`
	ClientReference   string `json:"client_reference,omitempty"`
}

// HandleStatus reinforces the 24h-window private note when WhatsApp reports a
// send failed with 131047 (outside the customer-service window). The note is
// posted at most once per conversation window (shared MarkNotePosted gate).
func (b *Bridge) HandleStatus(ctx context.Context, s StatusData) error {
	if s.Status != statusFailed || s.ErrorCode != errOutsideWindow {
		return nil
	}
	if s.ClientReference == "" {
		return nil
	}
	key, ok, err := b.out.store.OutboundConversation(s.ClientReference)
	if err != nil {
		return fmt.Errorf("resolve conversation: %w", err)
	}
	if !ok {
		return nil
	}
	convID, err := strconv.Atoi(key)
	if err != nil {
		return fmt.Errorf("conversation key %q: %w", key, err)
	}
	first, err := b.out.store.MarkNotePosted(key)
	if err != nil {
		return fmt.Errorf("mark note posted: %w", err)
	}
	if !first {
		return nil
	}
	if err := b.out.notes.CreateSystemNote(ctx, convID, failedWindowNote); err != nil {
		return fmt.Errorf("create note: %w", err)
	}
	return nil
}
