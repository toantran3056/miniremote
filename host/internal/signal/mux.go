package signal

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
)

// MuxConfig configures the multi-transport signaling multiplexer.
type MuxConfig struct {
	NostrRelays     []string
	MQTTBrokers     []string
	NostrSec        string
	NostrSubTopic   string
	MQTTSubTopics   []string
	Logger          *slog.Logger
	OnMessage       func(Delivery)
	OnDuplicate     func(Delivery) // optional observer for debug/RTT stats
	OnStatusChange  func(EndpointStatus)
}

// Multiplexer fans out publishes across all connected Nostr relays & MQTT brokers
// and deduplicates incoming envelopes by Envelope.ID.
type Multiplexer struct {
	cfg          MuxConfig
	nostrWorkers []*nostrRelayWorker
	mqttWorkers  []*mqttBrokerWorker
	dedupe       *ReplayCache

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewMultiplexer creates a Multiplexer ready to Start.
func NewMultiplexer(cfg MuxConfig) *Multiplexer {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	m := &Multiplexer{
		cfg:    cfg,
		dedupe: NewReplayCache(DefaultReplayTT),
	}
	for _, u := range cfg.NostrRelays {
		m.nostrWorkers = append(m.nostrWorkers, newNostrRelayWorker(
			u, cfg.NostrSec, cfg.NostrSubTopic, m.handleDelivery, cfg.OnStatusChange, cfg.Logger,
		))
	}
	for _, u := range cfg.MQTTBrokers {
		m.mqttWorkers = append(m.mqttWorkers, newMQTTBrokerWorker(
			u, cfg.MQTTSubTopics, m.handleDelivery, cfg.OnStatusChange, cfg.Logger,
		))
	}
	return m
}

// Start launches all relay and broker workers in background goroutines.
func (m *Multiplexer) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	m.cancel = cancel

	for _, w := range m.nostrWorkers {
		m.wg.Add(1)
		go func(worker *nostrRelayWorker) {
			defer m.wg.Done()
			worker.run(ctx)
		}(w)
	}
	for _, w := range m.mqttWorkers {
		m.wg.Add(1)
		go func(worker *mqttBrokerWorker) {
			defer m.wg.Done()
			worker.run(ctx)
		}(w)
	}
}

// Stop shuts down all workers and waits for clean exit.
func (m *Multiplexer) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	m.wg.Wait()
}

func (m *Multiplexer) handleDelivery(d Delivery) {
	if d.Envelope == nil || d.Envelope.ID == "" {
		return
	}
	if m.dedupe.CheckAndAdd(d.Envelope.ID, d.ReceivedAt) {
		if m.cfg.OnDuplicate != nil {
			m.cfg.OnDuplicate(d)
		}
		return
	}
	if m.cfg.OnMessage != nil {
		m.cfg.OnMessage(d)
	}
}

// Publish sends env concurrently to all currently connected Nostr relays and MQTT brokers.
// Succeeds if at least one transport accepts the publish.
func (m *Multiplexer) Publish(ctx context.Context, nostrTargetTopic, mqttTargetTopic string, env *Envelope) (int, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return 0, err
	}

	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		succeeded int
		lastErr   error
	)

	if nostrTargetTopic != "" {
		for _, w := range m.nostrWorkers {
			wg.Add(1)
			go func(worker *nostrRelayWorker) {
				defer wg.Done()
				if err := worker.publish(ctx, nostrTargetTopic, raw); err != nil {
					mu.Lock()
					lastErr = err
					mu.Unlock()
				} else {
					mu.Lock()
					succeeded++
					mu.Unlock()
				}
			}(w)
		}
	}

	if mqttTargetTopic != "" {
		for _, w := range m.mqttWorkers {
			wg.Add(1)
			go func(worker *mqttBrokerWorker) {
				defer wg.Done()
				if err := worker.publish(ctx, mqttTargetTopic, raw); err != nil {
					mu.Lock()
					lastErr = err
					mu.Unlock()
				} else {
					mu.Lock()
					succeeded++
					mu.Unlock()
				}
			}(w)
		}
	}

	wg.Wait()
	if succeeded == 0 {
		if lastErr == nil {
			lastErr = errors.New("no signaling transports connected")
		}
		return 0, lastErr
	}
	return succeeded, nil
}

// Statuses returns the current snapshot of all configured endpoints.
func (m *Multiplexer) Statuses() []EndpointStatus {
	out := make([]EndpointStatus, 0, len(m.nostrWorkers)+len(m.mqttWorkers))
	for _, w := range m.nostrWorkers {
		out = append(out, w.status())
	}
	for _, w := range m.mqttWorkers {
		out = append(out, w.status())
	}
	return out
}
