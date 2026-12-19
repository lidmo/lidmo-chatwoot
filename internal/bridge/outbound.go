package bridge

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"strconv"
	"time"

	"github.com/lidmo/lidmo-chatwoot/internal/chatwoot"
	"github.com/lidmo/lidmo-chatwoot/internal/lidmo"
)

const (
	windowDuration = 24 * time.Hour
	windowNote     = "<fora da janela de 24h; só um template reabre a conversa>"
	// whatsappTextLimit is WhatsApp's maximum text body length (runes).
	whatsappTextLimit = 4096
)

type lidmoSender interface {
	SendMessage(ctx context.Context, m lidmo.SendRequest) error
	UploadMedia(ctx context.Context, asset, filename, contentType string, data io.Reader) (string, error)
}

type chatwootNotifier interface {
	CreateSystemNote(ctx context.Context, conversationID int, content string) error
}

type attachmentDownloader interface {
	DownloadAttachment(ctx context.Context, url string) (data []byte, filename, contentType string, err error)
}

type outboundStore interface {
	ClaimOutbound(chatwootMsgID string) (bool, error)
	ReleaseOutbound(chatwootMsgID string) error
	LastInbound(conversationKey string) (time.Time, bool, error)
	MarkNotePosted(conversationKey string) (bool, error)
	SetOutboundConversation(clientReference, conversationKey string) error
	OutboundConversation(clientReference string) (string, bool, error)
}

type outboundDeps struct {
	lidmo lidmoSender
	notes chatwootNotifier
	att   attachmentDownloader
	store outboundStore
	asset string
	// tenantInbox is the numeric Chatwoot inbox id this connector serves. The
	// account-level webhook delivers events for every inbox; others are ignored.
	tenantInbox int
}

// WithOutbound wires the outbound collaborators; asset is the WhatsApp asset
// used as the sender ("from") and tenantInbox the numeric id of the only
// Chatwoot inbox whose outgoing messages are relayed.
func (b *Bridge) WithOutbound(l lidmoSender, n chatwootNotifier, a attachmentDownloader, s outboundStore, asset string, tenantInbox int) *Bridge {
	b.out = outboundDeps{lidmo: l, notes: n, att: a, store: s, asset: asset, tenantInbox: tenantInbox}
	return b
}

// Attachment is the first Chatwoot message attachment.
type Attachment struct {
	URL      string
	FileType string
}

// ChatwootWebhook is the subset of a Chatwoot message_created event used here.
type ChatwootWebhook struct {
	MessageType     string
	Private         bool
	InboxID         int // numeric inbox id of the message's conversation
	Content         string
	ConversationID  int
	MessageID       string
	ContactSourceID string
	Attachment      *Attachment
}

// mediaKind maps a Chatwoot file_type to a WhatsApp kind ("" = unsupported).
func mediaKind(fileType string) string {
	switch fileType {
	case "image", "audio", "video":
		return fileType
	case "file":
		return "document"
	}
	return ""
}

// HandleChatwootEvent sends an agent reply to WhatsApp via lidmo.
//
// Dedup: ClaimOutbound gates the send. A transient failure releases the claim
// and returns the error so Chatwoot's redelivery re-sends (client_reference
// keeps lidmo idempotent). A suspended tenant or a terminal 4xx (not 408/429) keeps the claim and returns nil.
func (b *Bridge) HandleChatwootEvent(ctx context.Context, w ChatwootWebhook) error {
	if w.MessageType != "outgoing" || w.Private {
		return nil
	}
	o := b.out
	// Tenant isolation: the account webhook covers every inbox in the Chatwoot
	// account; only this connector's inbox may reach its WhatsApp asset.
	if o.tenantInbox <= 0 || w.InboxID != o.tenantInbox {
		log.Printf("outbound: ignoring event for inbox %d (tenant %d)", w.InboxID, o.tenantInbox)
		return nil
	}
	claimed, err := o.store.ClaimOutbound(w.MessageID)
	if err != nil {
		return fmt.Errorf("claim outbound: %w", err)
	}
	if !claimed {
		return nil
	}

	b.maybePostWindowNote(ctx, w.ConversationID)

	req := lidmo.SendRequest{From: o.asset, To: w.ContactSourceID, ClientReference: w.MessageID}
	if w.Attachment != nil {
		kind := mediaKind(w.Attachment.FileType)
		if kind != "" {
			data, name, ct, derr := o.att.DownloadAttachment(ctx, w.Attachment.URL)
			if derr != nil {
				return b.release(w.MessageID, fmt.Errorf("download attachment: %w", derr))
			}
			id, uerr := o.lidmo.UploadMedia(ctx, o.asset, name, ct, bytes.NewReader(data))
			if uerr != nil {
				if lidmo.IsSuspended(uerr) || lidmo.IsClientError(uerr) {
					log.Printf("outbound: terminal upload error, message %s dropped: %v", w.MessageID, uerr)
					return nil
				}
				return b.release(w.MessageID, fmt.Errorf("upload media: %w", uerr))
			}
			req.Type = kind
			caption := chatwoot.PrepareCaption(kind, w.Content, "conv="+strconv.Itoa(w.ConversationID))
			req.Media = &lidmo.MediaRef{Kind: kind, ID: id, Caption: caption, Filename: name}
		}
	}
	if req.Media == nil {
		text := w.Content
		if r := []rune(text); len(r) > whatsappTextLimit {
			text = string(r[:whatsappTextLimit])
		}
		req.Type, req.Text = "text", text
	}

	if err := o.lidmo.SendMessage(ctx, req); err != nil {
		if lidmo.IsSuspended(err) || lidmo.IsClientError(err) {
			log.Printf("outbound: terminal send error, message %s dropped: %v", w.MessageID, err)
			return nil
		}
		return b.release(w.MessageID, fmt.Errorf("send message: %w", err))
	}
	// Best effort: lets a later message.status event resolve its conversation.
	if err := o.store.SetOutboundConversation(w.MessageID, strconv.Itoa(w.ConversationID)); err != nil {
		log.Printf("outbound: record conversation for %s: %v", w.MessageID, err)
	}
	return nil
}

func (b *Bridge) release(id string, cause error) error {
	if err := b.out.store.ReleaseOutbound(id); err != nil {
		log.Printf("outbound: release claim %s: %v", id, err)
	}
	return cause
}

// maybePostWindowNote posts, at most once per closed window, a private note
// warning that the 24h customer-service window has elapsed. Best effort.
func (b *Bridge) maybePostWindowNote(ctx context.Context, convID int) {
	key := strconv.Itoa(convID)
	ts, ok, err := b.out.store.LastInbound(key)
	if err != nil || !ok || b.now().Sub(ts) <= windowDuration {
		return
	}
	first, err := b.out.store.MarkNotePosted(key)
	if err != nil || !first {
		return
	}
	if err := b.out.notes.CreateSystemNote(ctx, convID, windowNote); err != nil {
		log.Printf("outbound: window note conv %d: %v", convID, err)
	}
}
