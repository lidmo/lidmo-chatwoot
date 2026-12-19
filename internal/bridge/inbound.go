// Package bridge moves messages between the Lidmo relay and Chatwoot.
package bridge

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"strconv"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/chatwoot"
)

type chatwootInbound interface {
	UpsertContact(ctx context.Context, sourceID, name string) (string, error)
	EnsureConversation(ctx context.Context, contactSourceID string) (int, error)
	CreateIncomingMessage(ctx context.Context, sourceID string, conversationID int, content, echoID string) error
	CreateIncomingMessageWithAttachment(ctx context.Context, sourceID string, conversationID int, caption, filename string, data io.Reader, contentType, echoID string) error
}

type mediaDownloader interface {
	DownloadMedia(ctx context.Context, mediaURLOrPath string) ([]byte, string, error)
}

type inboundStore interface {
	IsInboundForwarded(providerMessageID string) (bool, error)
	MarkInboundForwarded(providerMessageID string) error
	SetLastInbound(conversationKey string, ts time.Time) error
	ResetNotePosted(conversationKey string) error
}

// Bridge holds the collaborators shared by the inbound and outbound flows.
type Bridge struct {
	cw    chatwootInbound
	media mediaDownloader
	store inboundStore

	out outboundDeps
	now func() time.Time
}

// NewBridge builds a Bridge from its collaborators.
func NewBridge(cw chatwootInbound, media mediaDownloader, store inboundStore) *Bridge {
	return &Bridge{cw: cw, media: media, store: store, now: time.Now}
}

const unsupportedMediaPrefix = "[mídia não suportada] "

// HandleReceived forwards one relay message.received to Chatwoot.
//
// No-loss ordering: the message is recorded as forwarded only after Chatwoot
// accepted it. A non-terminal Chatwoot error is returned unrecorded so the
// relay retry re-sends it; the echo id keeps Chatwoot-side delivery idempotent.
func (b *Bridge) HandleReceived(ctx context.Context, d ReceivedData) error {
	done, err := b.store.IsInboundForwarded(d.ProviderMessageID)
	if err != nil {
		return fmt.Errorf("check forwarded: %w", err)
	}
	if done {
		return nil
	}
	if d.Type == typeReaction || d.Type == typeSystem {
		return nil
	}

	src, err := b.cw.UpsertContact(ctx, d.From, d.ContactName)
	if err != nil {
		return fmt.Errorf("upsert contact: %w", err)
	}
	convID, err := b.cw.EnsureConversation(ctx, src)
	if err != nil {
		return fmt.Errorf("ensure conversation: %w", err)
	}

	if d.MediaURL != "" {
		err = b.forwardMedia(ctx, src, convID, d)
	} else {
		content := d.Text
		if content == "" {
			// Structured types (location, contacts, order, flow) carry no text.
			content = "[mensagem do tipo " + d.Type + " não suportada neste canal]"
		}
		err = b.cw.CreateIncomingMessage(ctx, src, convID, content, d.ProviderMessageID)
	}
	if err != nil {
		return fmt.Errorf("deliver to chatwoot: %w", err)
	}

	if err := b.store.MarkInboundForwarded(d.ProviderMessageID); err != nil {
		return fmt.Errorf("mark forwarded: %w", err)
	}
	key := strconv.Itoa(convID)
	if err := b.store.SetLastInbound(key, d.Timestamp); err != nil {
		return fmt.Errorf("set last inbound: %w", err)
	}
	if err := b.store.ResetNotePosted(key); err != nil {
		return fmt.Errorf("reset note: %w", err)
	}
	return nil
}

// forwardMedia uploads the attachment, degrading to a text placeholder when
// the media cannot be fetched or Chatwoot terminally rejects it.
func (b *Bridge) forwardMedia(ctx context.Context, src string, convID int, d ReceivedData) error {
	fallback := func() error {
		return b.cw.CreateIncomingMessage(ctx, src, convID, unsupportedMediaPrefix+d.Caption, d.ProviderMessageID)
	}
	data, ct, err := b.media.DownloadMedia(ctx, d.MediaURL)
	if err != nil {
		return fallback()
	}
	err = b.cw.CreateIncomingMessageWithAttachment(ctx, src, convID, d.Caption, filenameFor(d, ct), bytes.NewReader(data), ct, d.ProviderMessageID)
	if err != nil && chatwoot.IsClientError(err) {
		return fallback()
	}
	return err
}

func filenameFor(d ReceivedData, contentType string) string {
	name := d.Type
	if name == "" {
		name = "media"
	}
	if mt, _, err := mime.ParseMediaType(contentType); err == nil {
		if exts, _ := mime.ExtensionsByType(mt); len(exts) > 0 {
			return name + exts[0]
		}
	}
	return name
}
