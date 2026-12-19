package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage/ingest"
)

const (
	// STATE_EVENTS_HEARTBEAT keeps reverse proxies from closing idle SSE streams
	// and detects half-open client sockets within bounded time.
	STATE_EVENTS_HEARTBEAT = 20 * time.Second

	// STATE_EVENTS_LIFETIME rotates long-lived SSE connections through session
	// authentication middleware so revoked or expired sessions cannot linger.
	STATE_EVENTS_LIFETIME = 5 * time.Minute

	// stateEventsWriteDeadline bounds individual frame writes to slow readers.
	stateEventsWriteDeadline = 10 * time.Second
)

var errEventStreamsClosed = errors.New("live event streams are closed")

// usageInternalChangeSource is implemented by *ingest.Pipeline so the multiplexed
// /api/events fan-out bridge receives usage change notifications without consuming
// any of the MAX_CHANGE_SUBSCRIBERS standalone /api/v1/usage/live client slots.
type usageInternalChangeSource interface {
	SubscribeChangesInternal() (<-chan struct{}, func())
}

// eventStreamHub provides a process-wide shutdown signal for SSE handlers and a
// ref-counted fan-out bridge so multiplexed /api/events tabs share one upstream
// usage subscription without competing against standalone /api/v1/usage/live
// readers. Lock order: usageBridgeMu before mu. Zero value is usable.
type eventStreamHub struct {
	usageBridgeMu sync.Mutex
	mu            sync.Mutex
	done          chan struct{}
	closed        bool
	usageSubs     map[chan struct{}]struct{}
	usageSource   usageChangeSource
	usageStopCh   chan struct{}
	usageUnsub    func()
}

func (hub *eventStreamHub) ensureDoneLocked() chan struct{} {
	if hub.done == nil {
		hub.done = make(chan struct{})
	}
	return hub.done
}

func (hub *eventStreamHub) Done() <-chan struct{} {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.ensureDoneLocked()
}

func (hub *eventStreamHub) IsClosed() bool {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return hub.closed
}

func (hub *eventStreamHub) Close() {
	hub.mu.Lock()
	if !hub.closed {
		hub.closed = true
		done := hub.ensureDoneLocked()
		close(done)
	}
	hub.mu.Unlock()

	hub.usageBridgeMu.Lock()
	hub.mu.Lock()
	stopCh := hub.usageStopCh
	unsub := hub.usageUnsub
	hub.usageStopCh = nil
	hub.usageUnsub = nil
	hub.usageSource = nil
	hub.mu.Unlock()
	hub.usageBridgeMu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if unsub != nil {
		unsub()
	}
}

func sameUsageSource(a, b usageChangeSource) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

func subscribeUpstreamUsage(source usageChangeSource) (<-chan struct{}, func(), error) {
	if internalSrc, ok := source.(usageInternalChangeSource); ok {
		ch, unsub := internalSrc.SubscribeChangesInternal()
		return ch, unsub, nil
	}
	return source.SubscribeChanges()
}

func (hub *eventStreamHub) SubscribeUsage(source usageChangeSource, skipCap bool) (<-chan struct{}, func(), error) {
	if source == nil {
		return nil, nil, nil
	}
	hub.mu.Lock()
	if hub.closed {
		hub.mu.Unlock()
		return nil, nil, errEventStreamsClosed
	}
	if !skipCap && len(hub.usageSubs) >= ingest.MAX_CHANGE_SUBSCRIBERS {
		hub.mu.Unlock()
		return nil, nil, ingest.ErrTooManySubscribers
	}
	if hub.usageSubs == nil {
		hub.usageSubs = make(map[chan struct{}]struct{})
	}
	var sub chan struct{}
	if hub.usageUnsub != nil && sameUsageSource(hub.usageSource, source) {
		sub = make(chan struct{}, 1)
		hub.usageSubs[sub] = struct{}{}
		hub.mu.Unlock()
	} else {
		hub.mu.Unlock()

		// Serialize concurrent first-time bridge creation so simultaneous
		// multiplexed connections attach to the same upstream subscription.
		hub.usageBridgeMu.Lock()
		hub.mu.Lock()
		if hub.closed {
			hub.mu.Unlock()
			hub.usageBridgeMu.Unlock()
			return nil, nil, errEventStreamsClosed
		}
		if !skipCap && len(hub.usageSubs) >= ingest.MAX_CHANGE_SUBSCRIBERS {
			hub.mu.Unlock()
			hub.usageBridgeMu.Unlock()
			return nil, nil, ingest.ErrTooManySubscribers
		}
		if hub.usageSubs == nil {
			hub.usageSubs = make(map[chan struct{}]struct{})
		}
		if hub.usageUnsub != nil && sameUsageSource(hub.usageSource, source) {
			sub = make(chan struct{}, 1)
			hub.usageSubs[sub] = struct{}{}
			hub.mu.Unlock()
			hub.usageBridgeMu.Unlock()
		} else {
			prevStop := hub.usageStopCh
			prevUnsub := hub.usageUnsub
			hub.usageStopCh = nil
			hub.usageUnsub = nil
			hub.usageSource = nil
			hub.mu.Unlock()
			if prevStop != nil {
				close(prevStop)
			}
			if prevUnsub != nil {
				prevUnsub()
			}
			upstreamCh, upstreamUnsub, err := subscribeUpstreamUsage(source)
			if err != nil {
				hub.usageBridgeMu.Unlock()
				return nil, nil, err
			}
			hub.mu.Lock()
			if hub.closed {
				hub.mu.Unlock()
				hub.usageBridgeMu.Unlock()
				upstreamUnsub()
				return nil, nil, errEventStreamsClosed
			}
			if !skipCap && len(hub.usageSubs) >= ingest.MAX_CHANGE_SUBSCRIBERS {
				hub.mu.Unlock()
				hub.usageBridgeMu.Unlock()
				upstreamUnsub()
				return nil, nil, ingest.ErrTooManySubscribers
			}
			stopCh := make(chan struct{})
			hub.usageSource = source
			hub.usageStopCh = stopCh
			hub.usageUnsub = upstreamUnsub
			sub = make(chan struct{}, 1)
			hub.usageSubs[sub] = struct{}{}
			hub.mu.Unlock()
			go hub.pumpUsage(upstreamCh, stopCh)
			hub.usageBridgeMu.Unlock()
		}
	}

	var once sync.Once
	return sub, func() {
		once.Do(func() {
			hub.mu.Lock()
			delete(hub.usageSubs, sub)
			needTeardown := len(hub.usageSubs) == 0 && hub.usageUnsub != nil
			hub.mu.Unlock()
			if !needTeardown {
				return
			}
			hub.usageBridgeMu.Lock()
			hub.mu.Lock()
			var stopCh chan struct{}
			var unsub func()
			if len(hub.usageSubs) == 0 && hub.usageUnsub != nil {
				stopCh = hub.usageStopCh
				unsub = hub.usageUnsub
				hub.usageStopCh = nil
				hub.usageUnsub = nil
				hub.usageSource = nil
			}
			hub.mu.Unlock()
			hub.usageBridgeMu.Unlock()
			if stopCh != nil {
				close(stopCh)
			}
			if unsub != nil {
				unsub()
			}
		})
	}, nil
}

func (hub *eventStreamHub) pumpUsage(upstream <-chan struct{}, stopCh <-chan struct{}) {
	for {
		select {
		case <-stopCh:
			return
		case _, ok := <-upstream:
			if !ok {
				return
			}
			hub.mu.Lock()
			for sub := range hub.usageSubs {
				select {
				case sub <- struct{}{}:
				default:
				}
			}
			hub.mu.Unlock()
		}
	}
}

type readyChannelsDTO struct {
	State   bool `json:"state"`
	Usage   bool `json:"usage"`
	Updates bool `json:"updates"`
}

type multiplexedReadyEvent struct {
	Type        string           `json:"type"`
	Version     uint64           `json:"version"`
	TimestampMS int64            `json:"timestamp_ms"`
	Channels    readyChannelsDTO `json:"channels"`
}

// stateEventsLive streams real-time state coordination events (`ready`, `state_sync`,
// and `sync_error` with authoritative sanitized snapshot) and multiplexes lightweight
// `usage` and `updates` invalidation signals over a single Server-Sent Events connection
// so each browser tab consumes at most one HTTP/1.1 connection instead of three.
//
// @Summary Stream live state synchronization events
// @Description Subscribe to Server-Sent Events carrying sanitized CPA configuration synchronization updates, plus multiplexed usage and release-update invalidation signals.
// @Tags Events
// @Produce text/event-stream
// @Security CookieAuth
// @Param usage query string false "Set to 1 or true to opt in to multiplexed usage invalidation signals on this stream"
// @Success 200 {string} string "Server-Sent Events stream"
// @Success 204 {string} string "No content when live coordination is disabled or in demo mode"
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /events [get]
// @Router /v1/events [get]
func (h *Handler) stateEventsLive(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.cfg.IsDemoMode {
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	streamShutdown := h.eventStreams.Done()
	if h.eventStreams.IsClosed() {
		writeError(writer, http.StatusServiceUnavailable, errEventStreamsClosed.Error())
		return
	}

	var (
		stateEvents       <-chan statecoord.Event
		stateShutdown     <-chan struct{}
		stateVersion      uint64
		hasState          bool
		stateAdmissionErr error
	)
	if h.stateCoord != nil {
		broker := h.stateCoord.Broker()
		events, unsubscribe, err := broker.Subscribe()
		if err != nil {
			stateAdmissionErr = err
		} else {
			defer unsubscribe()
			stateEvents = events
			stateShutdown = broker.Done()
			stateVersion = h.stateCoord.Version()
			hasState = true
		}
	}

	// Usage multiplexing is strictly opt-in (?usage=1) so older or state-only clients
	// opening /api/events never attach a usage listener or consume usage capacity.
	// Connections already admitted on the state broker are bounded by its 64-tab cap
	// and fan out from a single internal usage bridge without competing for standalone slots.
	usageParam := strings.TrimSpace(request.URL.Query().Get("usage"))
	wantUsage := strings.EqualFold(usageParam, "1") || strings.EqualFold(usageParam, "true")
	var (
		usageSignals      <-chan struct{}
		hasUsage          bool
		usageAdmissionErr error
	)
	if wantUsage {
		if source, ok := h.usage.(usageChangeSource); ok && source != nil {
			if ch, unsub, err := h.eventStreams.SubscribeUsage(source, hasState); err == nil && ch != nil {
				defer unsub()
				usageSignals = ch
				hasUsage = true
			} else if err != nil {
				usageAdmissionErr = err
			}
		}
	}

	var (
		updateCh           <-chan struct{}
		updateShutdown     <-chan struct{}
		hasUpdates         bool
		updateAdmissionErr error
	)
	if h.release != nil {
		if ch, unsub, err := h.updateSignals.Subscribe(); err == nil {
			defer unsub()
			updateCh = ch
			updateShutdown = h.updateSignals.Done()
			hasUpdates = true
		} else {
			updateAdmissionErr = err
		}
	}

	if !hasState && !hasUsage && !hasUpdates {
		for _, admissionErr := range []error{stateAdmissionErr, usageAdmissionErr, updateAdmissionErr} {
			if errors.Is(admissionErr, statecoord.ErrTooManySubscribers) ||
				errors.Is(admissionErr, statecoord.ErrBrokerClosed) ||
				errors.Is(admissionErr, ingest.ErrTooManySubscribers) ||
				errors.Is(admissionErr, ErrTooManyUpdateSubscribers) ||
				errors.Is(admissionErr, ErrUpdateSignalsClosed) ||
				errors.Is(admissionErr, errEventStreamsClosed) {
				writeError(writer, http.StatusServiceUnavailable, admissionErr.Error())
				return
			}
		}
		if stateAdmissionErr != nil {
			writeInternalError(writer, stateAdmissionErr)
			return
		}
		writer.WriteHeader(http.StatusNoContent)
		return
	}

	controller := http.NewResponseController(writer)
	writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	writer.Header().Set("X-Accel-Buffering", "no")

	writeFrame := func(frame string) bool {
		if controller.SetWriteDeadline(time.Now().Add(stateEventsWriteDeadline)) != nil {
			return false
		}
		if _, writeErr := io.WriteString(writer, frame); writeErr != nil {
			return false
		}
		return controller.Flush() == nil
	}

	readyPayload, _ := json.Marshal(multiplexedReadyEvent{
		Type:        statecoord.EventReady,
		Version:     stateVersion,
		TimestampMS: time.Now().UnixMilli(),
		Channels: readyChannelsDTO{
			State:   hasState,
			Usage:   hasUsage,
			Updates: hasUpdates,
		},
	})
	if !writeFrame(fmt.Sprintf("retry: 2000\nevent: ready\ndata: %s\n\n", readyPayload)) {
		return
	}

	heartbeat := time.NewTicker(STATE_EVENTS_HEARTBEAT)
	defer heartbeat.Stop()
	lifetime := time.NewTimer(STATE_EVENTS_LIFETIME)
	defer lifetime.Stop()

	// Coalesce burst usage signals without blocking state_sync or update delivery.
	var (
		usageCooldown  *time.Timer
		usageCooldownC <-chan time.Time
		usagePending   bool
	)
	defer func() {
		if usageCooldown != nil {
			usageCooldown.Stop()
		}
	}()

	for {
		select {
		case <-request.Context().Done():
			return
		case <-streamShutdown:
			return
		case <-stateShutdown:
			stateEvents = nil
			stateShutdown = nil
			hasState = false
			if !hasUsage && !hasUpdates {
				return
			}
		case <-updateShutdown:
			// Updates channel closed on shutdown; keep draining only if state or usage is live.
			updateCh = nil
			updateShutdown = nil
			hasUpdates = false
			if !hasState && !hasUsage {
				return
			}
		case <-lifetime.C:
			return
		case <-heartbeat.C:
			if !writeFrame(": keepalive\n\n") {
				return
			}
		case evt, ok := <-stateEvents:
			if !ok {
				return
			}
			encoded, marshalErr := json.Marshal(evt)
			if marshalErr != nil {
				continue
			}
			if !writeFrame(fmt.Sprintf("event: %s\ndata: %s\n\n", evt.Type, encoded)) {
				return
			}
		case _, ok := <-usageSignals:
			if !ok {
				usageSignals = nil
				continue
			}
			if usageCooldownC != nil {
				usagePending = true
				continue
			}
			if !writeFrame("event: usage\ndata: {}\n\n") {
				return
			}
			usageCooldown = time.NewTimer(USAGE_LIVE_MIN_GAP)
			usageCooldownC = usageCooldown.C
		case <-usageCooldownC:
			usageCooldown = nil
			usageCooldownC = nil
			if usagePending {
				usagePending = false
				if !writeFrame("event: usage\ndata: {}\n\n") {
					return
				}
				usageCooldown = time.NewTimer(USAGE_LIVE_MIN_GAP)
				usageCooldownC = usageCooldown.C
			}
		case _, ok := <-updateCh:
			if !ok {
				updateCh = nil
				continue
			}
			if !writeFrame("event: updates\ndata: {}\n\n") {
				return
			}
		}
	}
}

// getProjectedState returns the sanitized in-memory configuration projection
// wrapped in { version, data } in under 1ms.
//
// @Summary Get projected CPA state
// @Description Return the sanitized in-memory CPA configuration projection and its state version.
// @Tags Management
// @Produce json
// @Security CookieAuth
// @Success 200 {object} statecoord.StateEnvelope[SafeProjectedStateDTO]
// @Failure 401 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/management/state [get]
func (h *Handler) getProjectedState(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.stateCoord != nil {
		envelope, err := statecoord.ProjectTyped(request.Context(), h.stateCoord, func(state projectedConfigState, _ uint64) (SafeProjectedStateDTO, error) {
			return buildSafeProjectedStateDTO(state), nil
		})
		if err != nil {
			writeCPAFacadeError(writer, err)
			return
		}
		setStateVersionHeader(writer, envelope.Version)
		writeJSON(writer, http.StatusOK, envelope)
		return
	}

	loaded, err := h.loadUpstreamProjectedState(request.Context())
	if err != nil {
		writeCPAFacadeError(writer, err)
		return
	}
	setStateVersionHeader(writer, 1)
	writeJSON(writer, http.StatusOK, statecoord.StateEnvelope[SafeProjectedStateDTO]{
		Version: 1,
		Data:    buildSafeProjectedStateDTO(loaded),
	})
}
