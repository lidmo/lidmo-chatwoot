// Package store is the embedded local state (bbolt) for dedup (including relay replay) and 24h window tracking.
package store

import (
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"
)

var (
	bucketInbound      = []byte("inbound")
	bucketOutbound     = []byte("outbound")
	bucketLastInbound  = []byte("lastInbound")
	bucketNotePosted   = []byte("notePosted")
	bucketOutboundConv = []byte("outboundConv")

	bucketRelayEventDedup = []byte("relay_event_dedup")
)

// Store wraps a bbolt database.
type Store struct {
	db        *bolt.DB
	now       func() time.Time
	lastSweep time.Time
}

// Open opens (creating if needed) the database at path and creates all buckets.
func Open(path string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return nil, fmt.Errorf("open bbolt: %w", err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketInbound, bucketOutbound, bucketLastInbound, bucketNotePosted, bucketOutboundConv, bucketRelayEventDedup} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create buckets: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) has(bucket []byte, key string) (bool, error) {
	var found bool
	err := s.db.View(func(tx *bolt.Tx) error {
		found = tx.Bucket(bucket).Get([]byte(key)) != nil
		return nil
	})
	return found, err
}

// claim sets key if absent; returns true only when newly set.
func (s *Store) claim(bucket []byte, key string) (bool, error) {
	var created bool
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b.Get([]byte(key)) != nil {
			return nil
		}
		created = true
		return b.Put([]byte(key), []byte(time.Now().UTC().Format(time.RFC3339)))
	})
	return created, err
}

func (s *Store) remove(bucket []byte, key string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucket).Delete([]byte(key))
	})
}

// IsInboundForwarded is a pure read: whether the provider message was already forwarded.
func (s *Store) IsInboundForwarded(providerMessageID string) (bool, error) {
	return s.has(bucketInbound, providerMessageID)
}

// MarkInboundForwarded records the message as forwarded; call only after Chatwoot accepts it.
func (s *Store) MarkInboundForwarded(providerMessageID string) error {
	_, err := s.claim(bucketInbound, providerMessageID)
	return err
}

// ClaimOutbound returns true only on the first claim of the Chatwoot message id.
func (s *Store) ClaimOutbound(chatwootMsgID string) (bool, error) {
	return s.claim(bucketOutbound, chatwootMsgID)
}

// ReleaseOutbound removes a claim so a redelivery can be re-sent.
func (s *Store) ReleaseOutbound(chatwootMsgID string) error {
	return s.remove(bucketOutbound, chatwootMsgID)
}

// SetLastInbound records the last inbound timestamp for a conversation.
func (s *Store) SetLastInbound(conversationKey string, ts time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketLastInbound).Put([]byte(conversationKey), []byte(ts.UTC().Format(time.RFC3339)))
	})
}

// LastInbound returns the last inbound timestamp, and whether one was found.
func (s *Store) LastInbound(conversationKey string) (time.Time, bool, error) {
	var (
		ts    time.Time
		found bool
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketLastInbound).Get([]byte(conversationKey))
		if v == nil {
			return nil
		}
		parsed, err := time.Parse(time.RFC3339, string(v))
		if err != nil {
			return fmt.Errorf("parse last inbound: %w", err)
		}
		ts, found = parsed, true
		return nil
	})
	return ts, found, err
}

// MarkNotePosted returns true only the first time per key until ResetNotePosted.
func (s *Store) MarkNotePosted(conversationKey string) (bool, error) {
	return s.claim(bucketNotePosted, conversationKey)
}

// ResetNotePosted clears the note marker (on new inbound).
func (s *Store) ResetNotePosted(conversationKey string) error {
	return s.remove(bucketNotePosted, conversationKey)
}

// SetOutboundConversation maps a send's client_reference to its conversation key,
// so a later message.status event can be resolved back to the conversation.
func (s *Store) SetOutboundConversation(clientReference, conversationKey string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketOutboundConv).Put([]byte(clientReference), []byte(conversationKey))
	})
}

// OutboundConversation returns the conversation key recorded for a client_reference.
func (s *Store) OutboundConversation(clientReference string) (string, bool, error) {
	var (
		key   string
		found bool
	)
	err := s.db.View(func(tx *bolt.Tx) error {
		if v := tx.Bucket(bucketOutboundConv).Get([]byte(clientReference)); v != nil {
			key, found = string(v), true
		}
		return nil
	})
	return key, found, err
}

// relaySweepInterval throttles the purge of expired relay event records.
const relaySweepInterval = time.Hour

// RelayEventSeen is a pure read: whether the relay event id was recorded and
// has not expired.
func (s *Store) RelayEventSeen(id string) (bool, error) {
	var seen bool
	err := s.db.View(func(tx *bolt.Tx) error {
		v := tx.Bucket(bucketRelayEventDedup).Get([]byte(id))
		if v == nil {
			return nil
		}
		expiresAt, err := time.Parse(time.RFC3339, string(v))
		if err != nil {
			return fmt.Errorf("parse relay event expiry: %w", err)
		}
		seen = s.now().Before(expiresAt)
		return nil
	})
	return seen, err
}

// RecordRelayEvent records the event id until now+ttl; call only after the
// event was processed successfully. It also purges expired records, at most
// once per relaySweepInterval, so the bucket does not grow without bound.
func (s *Store) RecordRelayEvent(id string, ttl time.Duration) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketRelayEventDedup)
		now := s.now()
		// lastSweep is only touched inside Update, which bbolt serializes.
		if now.Sub(s.lastSweep) >= relaySweepInterval {
			if err := sweepExpired(b, now); err != nil {
				return err
			}
			s.lastSweep = now
		}
		return b.Put([]byte(id), []byte(now.Add(ttl).UTC().Format(time.RFC3339)))
	})
}

// sweepExpired deletes expired (or unreadable) entries. Keys are collected
// first because deleting while iterating a bbolt cursor can skip entries.
func sweepExpired(b *bolt.Bucket, now time.Time) error {
	var expired [][]byte
	err := b.ForEach(func(k, v []byte) error {
		if expiresAt, err := time.Parse(time.RFC3339, string(v)); err != nil || !now.Before(expiresAt) {
			expired = append(expired, append([]byte(nil), k...))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, k := range expired {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}
