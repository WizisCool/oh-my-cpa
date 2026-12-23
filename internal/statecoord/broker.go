// Package statecoord provides an in-memory state projection coordinator with
// singleflight cold-loading, debounced write-behind persistence, and an SSE
// event broker for real-time reconciliation and rollback notifications.
package statecoord

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

const (
	// MAX_SUBSCRIBERS bounds concurrent SSE readers so runaway tabs cannot exhaust
	// file descriptors or memory; matches OMC's live-channel subscriber cap.
	MAX_SUBSCRIBERS = 64

	// subscriberBufferSize absorbs short bursts per SSE client without blocking
	// publishers on slow network readers.
	subscriberBufferSize = 16

	// brokerHistoryLimit retains recent version->scopes commits so reconnecting
	// browser tabs can invalidate only the scopes that changed while hidden
	// instead of invalidating every query cache across the console.
	brokerHistoryLimit = 64
)

// Event types emitted on the state coordination SSE stream.
const (
	EventReady     = "ready"
	EventStateSync = "state_sync"
	EventSyncError = "sync_error"
)

var (
	// ErrTooManySubscribers refuses new SSE connections once MAX_SUBSCRIBERS is reached.
	ErrTooManySubscribers = errors.New("too many live event subscribers")
	// ErrBrokerClosed reports a subscription attempt after shutdown began.
	ErrBrokerClosed = errors.New("live event broker is closed")
)

// Event is a serialized state notification broadcast to connected consoles.
// Data must contain only sanitized, secret-free projections.
type Event struct {
	Type         string   `json:"type"`
	Version      uint64   `json:"version"`
	Epoch        string   `json:"epoch,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	MissedScopes []string `json:"missed_scopes,omitempty"`
	Code         string   `json:"code,omitempty"`
	Error        string   `json:"error,omitempty"`
	Data         any      `json:"data,omitempty"`
	TimestampMS  int64    `json:"timestamp_ms"`
}

type brokerHistoryEntry struct {
	version uint64
	scopes  []string
	isFull  bool
}

// Broker fans out state events to active SSE subscribers without blocking writers.
// Its mutex is an independent leaf lock: Publish never performs I/O or waits on readers.
type Broker struct {
	mu          sync.Mutex
	epoch       string
	subscribers map[uint64]chan Event
	nextID      uint64
	history     []brokerHistoryEntry
	done        chan struct{}
	isClosed    bool
}

func newBrokerEpoch() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("t%x", time.Now().UnixNano())
}

// NewBroker constructs a live SSE event broker ready for subscriptions.
func NewBroker() *Broker {
	return &Broker{
		epoch:       newBrokerEpoch(),
		subscribers: make(map[uint64]chan Event),
		done:        make(chan struct{}),
	}
}

// Epoch returns the unique server-process identifier binding numeric state
// versions to this broker's history across restarts.
func (b *Broker) Epoch() string {
	if b == nil {
		return ""
	}
	return b.epoch
}

// Subscribe registers one SSE listener and returns its receive channel plus an
// idempotent cleanup callback that removes the listener on disconnect.
func (b *Broker) Subscribe() (<-chan Event, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.isClosed {
		return nil, nil, ErrBrokerClosed
	}
	if len(b.subscribers) >= MAX_SUBSCRIBERS {
		return nil, nil, ErrTooManySubscribers
	}

	b.nextID++
	id := b.nextID
	ch := make(chan Event, subscriberBufferSize)
	b.subscribers[id] = ch

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subscribers, id)
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe, nil
}

// Publish broadcasts evt to every active subscriber using non-blocking sends.
// If a slow subscriber's buffer is full, its oldest queued frame is dropped in
// favor of the newest state event so the latest version/rollback always wins.
func (b *Broker) Publish(evt Event) {
	if evt.TimestampMS == 0 {
		evt.TimestampMS = time.Now().UnixMilli()
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.isClosed {
		return
	}

	if evt.Version > 0 && (evt.Type == EventStateSync || evt.Type == EventSyncError) {
		entry := brokerHistoryEntry{
			version: evt.Version,
			scopes:  slices.Clone(evt.Scopes),
			isFull:  len(evt.Scopes) == 0 || evt.Type == EventSyncError,
		}
		if len(b.history) >= brokerHistoryLimit {
			copy(b.history, b.history[1:])
			b.history[len(b.history)-1] = entry
		} else {
			b.history = append(b.history, entry)
		}
	}

	for _, ch := range b.subscribers {
		select {
		case ch <- evt:
		default:
			// Evict stale buffered notification so the newest reconciliation frame fits.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- evt:
			default:
			}
		}
	}
}

// ScopesSince returns the deduplicated sorted union of scopes committed after
// sinceVersion up through currentVersion when sinceEpoch matches this broker's
// process epoch and the bounded history covers the full range without a gap or
// sync_error. Returns (nil, false) when callers should fall back to broad
// reconciliation (for example after an OMC restart).
func (b *Broker) ScopesSince(sinceEpoch string, sinceVersion, currentVersion uint64) ([]string, bool) {
	if b == nil || sinceEpoch == "" || sinceEpoch != b.epoch {
		return nil, false
	}
	if sinceVersion == 0 || sinceVersion > currentVersion {
		return nil, false
	}
	if sinceVersion == currentVersion {
		return []string{}, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.history) == 0 {
		return nil, false
	}
	// If our ring buffer evicted entries after sinceVersion, we cannot prove
	// which scopes were missed.
	if b.history[0].version > sinceVersion+1 {
		return nil, false
	}
	scopeSet := make(map[string]struct{})
	expectedVersion := sinceVersion + 1
	for _, entry := range b.history {
		if entry.version <= sinceVersion {
			continue
		}
		if entry.version != expectedVersion || entry.isFull {
			// Interior unpublished version gap (such as a cold baseline reload)
			// or full-scope/sync_error entry: require broad reconciliation.
			return nil, false
		}
		for _, scope := range entry.scopes {
			if scope != "" {
				scopeSet[scope] = struct{}{}
			}
		}
		expectedVersion++
		if entry.version == currentVersion {
			break
		}
	}
	if expectedVersion != currentVersion+1 {
		return nil, false
	}
	out := make([]string, 0, len(scopeSet))
	for scope := range scopeSet {
		out = append(out, scope)
	}
	slices.Sort(out)
	return out, true
}

// SubscriberCount reports the current number of connected SSE streams.
func (b *Broker) SubscriberCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subscribers)
}

// Done closes when Close is invoked during server shutdown.
func (b *Broker) Done() <-chan struct{} {
	return b.done
}

// Close terminates all open SSE streams so http.Server.Shutdown does not block
// waiting for long-lived event-stream connections to go idle.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.isClosed {
		return
	}
	b.isClosed = true
	clear(b.subscribers)
	close(b.done)
}
