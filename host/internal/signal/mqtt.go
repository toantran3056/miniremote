package signal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type mqttBrokerWorker struct {
	url             string
	subscribeTopics []string
	onDelivery      func(Delivery)
	onStatus        func(EndpointStatus)
	logger          *slog.Logger

	mu     sync.RWMutex
	client mqtt.Client
	state  TransportState
	err    string
}

func newMQTTBrokerWorker(url string, subscribeTopics []string, onDelivery func(Delivery), onStatus func(EndpointStatus), logger *slog.Logger) *mqttBrokerWorker {
	return &mqttBrokerWorker{
		url:             url,
		subscribeTopics: subscribeTopics,
		onDelivery:      onDelivery,
		onStatus:        onStatus,
		logger:          logger,
		state:           StateDisconnected,
	}
}

func (w *mqttBrokerWorker) setStatus(st TransportState, errMsg string) {
	w.mu.Lock()
	w.state = st
	w.err = errMsg
	w.mu.Unlock()
	if w.onStatus != nil {
		w.onStatus(EndpointStatus{
			Kind:      "mqtt",
			URL:       w.url,
			State:     st,
			LastError: errMsg,
			UpdatedAt: time.Now(),
		})
	}
}

func (w *mqttBrokerWorker) status() EndpointStatus {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return EndpointStatus{
		Kind:      "mqtt",
		URL:       w.url,
		State:     w.state,
		LastError: w.err,
		UpdatedAt: time.Now(),
	}
}

func randomClientID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "mr-host-" + hex.EncodeToString(b[:])
}

func (w *mqttBrokerWorker) run(ctx context.Context) {
	backoff := 1 * time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			w.setStatus(StateDisconnected, "")
			return
		}

		w.setStatus(StateConnecting, "")
		opts := mqtt.NewClientOptions().
			AddBroker(w.url).
			SetClientID(randomClientID()).
			SetCleanSession(true).
			SetOrderMatters(false).
			SetKeepAlive(30 * time.Second).
			SetConnectTimeout(10 * time.Second).
			SetAutoReconnect(true).
			SetConnectRetry(false).
			SetMaxReconnectInterval(maxBackoff)

		opts.OnConnect = func(c mqtt.Client) {
			for _, topic := range w.subscribeTopics {
				tok := c.Subscribe(topic, 1, func(_ mqtt.Client, msg mqtt.Message) {
					var env Envelope
					if err := json.Unmarshal(msg.Payload(), &env); err != nil {
						return
					}
					if w.onDelivery != nil {
						w.onDelivery(Delivery{
							Envelope:   &env,
							SourceKind: "mqtt",
							SourceURL:  w.url,
							ReceivedAt: time.Now(),
						})
					}
				})
				if !tok.WaitTimeout(5 * time.Second) {
					w.logger.Warn("mqtt subscribe timeout", "url", w.url, "topic", topic)
				} else if tok.Error() != nil {
					w.logger.Warn("mqtt subscribe error", "url", w.url, "topic", topic, "err", tok.Error())
				}
			}
			w.setStatus(StateConnected, "")
			w.logger.Info("mqtt broker connected", "url", w.url)
		}

		opts.OnConnectionLost = func(_ mqtt.Client, err error) {
			errMsg := "connection lost"
			if err != nil {
				errMsg = err.Error()
			}
			w.logger.Debug("mqtt connection lost", "url", w.url, "err", errMsg)
			w.setStatus(StateError, errMsg)
		}

		client := mqtt.NewClient(opts)
		tok := client.Connect()
		if !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
			errMsg := "connect timeout"
			if tok.Error() != nil {
				errMsg = tok.Error().Error()
			}
			w.logger.Debug("mqtt connect failed", "url", w.url, "err", errMsg, "backoff", backoff)
			w.setStatus(StateError, errMsg)
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		w.mu.Lock()
		w.client = client
		w.mu.Unlock()
		backoff = 1 * time.Second

		<-ctx.Done()
		w.mu.Lock()
		w.client = nil
		w.mu.Unlock()
		client.Disconnect(250)
		w.setStatus(StateDisconnected, "")
		return
	}
}

func (w *mqttBrokerWorker) publish(ctx context.Context, topic string, payload []byte) error {
	w.mu.RLock()
	client := w.client
	w.mu.RUnlock()
	if client == nil || !client.IsConnected() {
		return fmt.Errorf("mqtt broker %s not connected", w.url)
	}
	tok := client.Publish(topic, 1, false, payload)
	done := make(chan struct{})
	go func() {
		tok.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return fmt.Errorf("mqtt publish timeout on %s", w.url)
	case <-done:
		return tok.Error()
	}
}
