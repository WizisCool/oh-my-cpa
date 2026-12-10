package ranking

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sync"
)

const (
	maxEncodedSnapshotVariants = 64
	maxAvatarCacheEntries      = 512
	maxAvatarCacheBytes        = 16 * 1024 * 1024
)

// EncodedPayload holds pre-serialized wire JSON and optional gzip-compressed bytes
// for an immutable leaderboard snapshot.
type EncodedPayload struct {
	Raw  []byte
	Gzip []byte
}

// LeaderboardSnapshot is a read-only, immutable cached leaderboard snapshot with an
// O(1) client_id lookup index, a content-derived SnapshotVersion for pagination consistency,
// and lazily built wire payloads.
type LeaderboardSnapshot struct {
	Data            LeaderboardResponse
	ClientIndex     map[string]int
	SnapshotVersion string

	encodedMu sync.RWMutex
	encoded   map[string]EncodedPayload
}

func hashLengthPrefixed(h hash.Hash, value string) {
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(value)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(value))
}

func hashUint64(h hash.Hash, value uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	_, _ = h.Write(buf[:])
}

// ComputeSnapshotVersion hashes the leaderboard window and ordered standings so paginated
// clients detect standings changes even when an upstream service omits or reuses generated_at.
func ComputeSnapshotVersion(data LeaderboardResponse) string {
	h := sha256.New()
	hashLengthPrefixed(h, data.Board)
	hashLengthPrefixed(h, data.Period)
	hashLengthPrefixed(h, data.Start)
	if data.End != nil {
		_, _ = h.Write([]byte{1})
		hashLengthPrefixed(h, *data.End)
	} else {
		_, _ = h.Write([]byte{0})
	}
	hashLengthPrefixed(h, data.GeneratedAt)
	hashUint64(h, uint64(len(data.Entries)))
	for _, entry := range data.Entries {
		hashUint64(h, uint64(entry.Rank))
		hashLengthPrefixed(h, entry.ClientID)
		hashLengthPrefixed(h, entry.DisplayName)
		hashLengthPrefixed(h, entry.AvatarID)
		if entry.AvatarURL != nil {
			_, _ = h.Write([]byte{1})
			hashLengthPrefixed(h, *entry.AvatarURL)
		} else {
			_, _ = h.Write([]byte{0})
		}
		hashUint64(h, uint64(len(entry.ReportingClients)))
		for _, slug := range entry.ReportingClients {
			hashLengthPrefixed(h, slug)
		}
		hashLengthPrefixed(h, entry.Metric)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return hex.EncodeToString(sum[:16])
}

func newLeaderboardSnapshot(data LeaderboardResponse) *LeaderboardSnapshot {
	index := make(map[string]int, len(data.Entries))
	for i, entry := range data.Entries {
		if entry.ClientID != "" {
			if _, exists := index[entry.ClientID]; !exists {
				index[entry.ClientID] = i
			}
		}
	}
	return &LeaderboardSnapshot{
		Data:            data,
		ClientIndex:     index,
		SnapshotVersion: ComputeSnapshotVersion(data),
	}
}

// LookupEntry returns the first leaderboard row matching clientID in O(1) time.
func (s *LeaderboardSnapshot) LookupEntry(clientID string) (LeaderboardEntry, bool) {
	if s == nil || clientID == "" {
		return LeaderboardEntry{}, false
	}
	idx, ok := s.ClientIndex[clientID]
	if !ok || idx < 0 || idx >= len(s.Data.Entries) {
		return LeaderboardEntry{}, false
	}
	return s.Data.Entries[idx], true
}

// GetOrBuildEncoded returns cached wire JSON/gzip bytes for key (typically myClientID),
// building and storing them once on first access.
func (s *LeaderboardSnapshot) GetOrBuildEncoded(
	key string,
	build func(*LeaderboardSnapshot) (EncodedPayload, error),
) (EncodedPayload, error) {
	s.encodedMu.RLock()
	if payload, ok := s.encoded[key]; ok {
		s.encodedMu.RUnlock()
		return payload, nil
	}
	s.encodedMu.RUnlock()

	s.encodedMu.Lock()
	defer s.encodedMu.Unlock()
	if payload, ok := s.encoded[key]; ok {
		return payload, nil
	}
	payload, err := build(s)
	if err != nil {
		return EncodedPayload{}, err
	}
	if s.encoded == nil || len(s.encoded) >= maxEncodedSnapshotVariants {
		s.encoded = make(map[string]EncodedPayload, 2)
	}
	s.encoded[key] = payload
	return payload, nil
}

// avatarLRUCache bounds cached avatar binaries by both entry count and total byte size,
// evicting least-recently-used entries instead of wiping the whole cache at once.
type avatarLRUCache struct {
	maxEntries int
	maxBytes   int
	totalBytes int
	order      *list.List
	items      map[string]*list.Element
}

type avatarLRUItem struct {
	key  string
	img  AvatarImage
	size int
}

func newAvatarLRUCache(maxEntries, maxBytes int) *avatarLRUCache {
	return &avatarLRUCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		order:      list.New(),
		items:      make(map[string]*list.Element),
	}
}

func (c *avatarLRUCache) Get(key string) (AvatarImage, bool) {
	elem, ok := c.items[key]
	if !ok {
		return AvatarImage{}, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*avatarLRUItem).img, true
}

func (c *avatarLRUCache) Set(key string, img AvatarImage) {
	size := len(img.Data)
	if size > c.maxBytes {
		return
	}
	if elem, ok := c.items[key]; ok {
		item := elem.Value.(*avatarLRUItem)
		c.totalBytes -= item.size
		item.img = img
		item.size = size
		c.totalBytes += size
		c.order.MoveToFront(elem)
	} else {
		item := &avatarLRUItem{key: key, img: img, size: size}
		c.items[key] = c.order.PushFront(item)
		c.totalBytes += size
	}
	for len(c.items) > c.maxEntries || c.totalBytes > c.maxBytes {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		item := oldest.Value.(*avatarLRUItem)
		delete(c.items, item.key)
		c.totalBytes -= item.size
	}
}

func (c *avatarLRUCache) Clear() {
	c.order.Init()
	clear(c.items)
	c.totalBytes = 0
}

// inflightGroup deduplicates concurrent identical upstream fetches while respecting
// each waiter's individual context cancellation without aborting sibling waiters.
type inflightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*inflightCall[T]
}

type inflightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func (g *inflightGroup[T]) Do(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*inflightCall[T])
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-call.done:
			return call.val, call.err
		}
	}
	call := &inflightCall[T]{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		defer func() {
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
			close(call.done)
		}()
		call.val, call.err = fn()
	}()

	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-call.done:
		return call.val, call.err
	}
}
