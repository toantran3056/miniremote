package signal

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/nbd-wtf/go-nostr"
)

// TransportState represents the connection state of a single relay or broker.
type TransportState string

const (
	StateConnecting   TransportState = "connecting"
	StateConnected    TransportState = "connected"
	StateDisconnected TransportState = "disconnected"
	StateError        TransportState = "error"
)

// EndpointStatus reports the live status of one Nostr relay or MQTT broker.
type EndpointStatus struct {
	Kind      string         `json:"kind"` // "nostr" or "mqtt"
	URL       string         `json:"url"`
	State     TransportState `json:"state"`
	LastError string         `json:"lastError,omitempty"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

// Delivery represents an envelope received from a specific transport endpoint.
type Delivery struct {
	Envelope   *Envelope
	SourceKind string
	SourceURL  string
	ReceivedAt time.Time
}

type nostrRelayWorker struct {
	url            string
	nostrSec       string
	subscribeTopic string
	onDelivery     func(Delivery)
	onStatus       func(EndpointStatus)
	logger         *slog.Logger

	mu    sync.RWMutex
	relay *nostr.Relay
	state TransportState
	err   string
}

func newNostrRelayWorker(url, nostrSec, subscribeTopic string, onDelivery func(Delivery), onStatus func(EndpointStatus), logger *slog.Logger) *nostrRelayWorker {
	return &nostrRelayWorker{
		url:            url,
		nostrSec:       nostrSec,
		subscribeTopic: subscribeTopic,
		onDelivery:     onDelivery,
		onStatus:       onStatus,
		logger:         logger,
		state:          StateDisconnected,
	}
}

func (w *nostrRelayWorker) setStatus(st TransportState, errMsg string) {
	w.mu.Lock()
	w.state = st
	w.err = errMsg
	w.mu.Unlock()
	if w.onStatus != nil {
		w.onStatus(EndpointStatus{
			Kind:      "nostr",
			URL:       w.url,
			State:     st,
			LastError: errMsg,
			UpdatedAt: time.Now(),
		})
	}
}

func (w *nostrRelayWorker) status() EndpointStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return EndpointStatus{
		Kind:      "nostr",
		URL:       w.url,
		State:     w.state,
		LastError: w.err,
		UpdatedAt: time.Now(),
	}
}

func (w *nostrRelayWorker) run(ctx context.Context) {
	backoff := 1 * time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			w.setStatus(StateDisconnected, "")
			return
		}

		w.setStatus(StateConnecting, "")
		dialCtx, cancelDial := context.WithTimeout(ctx, 10*time.Second)
		relay, err := nostr.RelayConnect(dialCtx, w.url)
		cancelDial()
		if err != nil {
			w.logger.Debug("nostr connect failed", "url", w.url, "err", err, "backoff", backoff)
			w.setStatus(StateError, err.Error())
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		subCtx, cancelSub := context.WithCancel(ctx)
		filters := nostr.Filters{{
			Kinds: []int{NostrEphemeralKind},
			Tags:  nostr.TagMap{"t": []string{w.subscribeTopic}},
		}}
		sub, err := relay.Subscribe(subCtx, filters)
		if err != nil {
			cancelSub()
			relay.Close()
			w.logger.Debug("nostr subscribe failed", "url", w.url, "err", err)
			w.setStatus(StateError, err.Error())
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		w.mu.Lock()
		w.relay = relay
		w.mu.Unlock()
		backoff = 1 * time.Second
		w.setStatus(StateConnected, "")
		w.logger.Info("nostr relay connected", "url", w.url)

		// Read loop until subscription ends or context cancels.
		done := false
		for !done {
			select {
			case <-ctx.Done():
				done = true
			case evt, ok := <-sub.Events:
				if !ok {
					done = true
					break
				}
				if evt == nil {
					continue
				}
				var env Envelope
				if err := json.Unmarshal([]byte(evt.Content), &env); err != nil {
					continue
				}
				if w.onDelivery != nil {
					w.onDelivery(Delivery{
						Envelope:   &env,
						SourceKind: "nostr",
						SourceURL:  w.url,
						ReceivedAt: time.Now(),
					})
				}
			case <-relay.Context().Done():
				done = true
			}
		}

		w.mu.Lock()
		w.relay = nil
		w.mu.Unlock()
		cancelSub()
		relay.Close()

		if ctx.Err() != nil {
			w.setStatus(StateDisconnected, "")
			return
		}
		w.setStatus(StateError, "disconnected; reconnecting")
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (w *nostrRelayWorker) publish(ctx context.Context, targetTopic string, envJSON []byte) error {
	w.mu.RLock()
	relay := w.relay
	w.mu.RUnlock()
	if relay == nil {
		return fmt.Errorf("nostr relay %s not connected", w.url)
	}

	evt := nostr.Event{
		CreatedAt: nostr.Now(),
		Kind:      NostrEphemeralKind,
		Tags:      nostr.Tags{{"t", targetTopic}},
		Content:   string(envJSON),
	}
	if err := evt.Sign(w.nostrSec); err != nil {
		return fmt.Errorf("sign nostr event: %w", err)
	}

	pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return relay.Publish(pubCtx, evt)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
