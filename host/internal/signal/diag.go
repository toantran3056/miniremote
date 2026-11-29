package signal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nbd-wtf/go-nostr"
)

// ProbeResult captures the live round-trip test outcome for one relay or broker.
type ProbeResult struct {
	Kind           string
	URL            string
	Connected      bool
	WriteAccepted  bool
	RoundTripOK    bool
	LatencyMS      int64
	Error          string
}

// RunSignalDiag tests every Nostr relay (ephemeral kind 25050 publish + receive)
// and every MQTT broker (WSS publish + receive) in parallel.
func RunSignalDiag(ctx context.Context, nostrRelays, mqttBrokers []string) []ProbeResult {
	results := make([]ProbeResult, len(nostrRelays)+len(mqttBrokers))
	var wg sync.WaitGroup

	for i, url := range nostrRelays {
		wg.Add(1)
		go func(idx int, u string) {
			defer wg.Done()
			results[idx] = probeNostrRelay(ctx, u)
		}(i, url)
	}

	offset := len(nostrRelays)
	for i, url := range mqttBrokers {
		wg.Add(1)
		go func(idx int, u string) {
			defer wg.Done()
			results[idx] = probeMQTTBroker(ctx, u)
		}(offset+i, url)
	}

	wg.Wait()
	return results
}

func randomHex12() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func probeNostrRelay(parent context.Context, url string) ProbeResult {
	res := ProbeResult{Kind: "nostr", URL: url}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()

	relay, err := nostr.RelayConnect(ctx, url)
	if err != nil {
		res.Error = fmt.Sprintf("connect: %v", err)
		return res
	}
	defer relay.Close()
	res.Connected = true

	topic := "mrdiag-" + randomHex12()
	sub, err := relay.Subscribe(ctx, nostr.Filters{{
		Kinds: []int{NostrEphemeralKind},
		Tags:  nostr.TagMap{"t": []string{topic}},
	}})
	if err != nil {
		res.Error = fmt.Sprintf("subscribe: %v", err)
		return res
	}

	// Give relay a brief moment to register the subscription (or wait for EOSE).
	select {
	case <-sub.EndOfStoredEvents:
	case <-time.After(1500 * time.Millisecond):
	case <-ctx.Done():
		res.Error = "subscribe eose timeout"
		return res
	}

	sk := nostr.GeneratePrivateKey()
	payload := "diag-" + randomHex12()
	evt := nostr.Event{
		CreatedAt: nostr.Now(),
		Kind:      NostrEphemeralKind,
		Tags:      nostr.Tags{{"t", topic}},
		Content:   payload,
	}
	if err := evt.Sign(sk); err != nil {
		res.Error = fmt.Sprintf("sign: %v", err)
		return res
	}

	start := time.Now()
	if err := relay.Publish(ctx, evt); err != nil {
		res.Error = fmt.Sprintf("publish rejected: %v", err)
		return res
	}
	res.WriteAccepted = true

	recvTimer := time.NewTimer(6 * time.Second)
	defer recvTimer.Stop()
	for {
		select {
		case got, ok := <-sub.Events:
			if !ok {
				res.Error = "subscription closed before event received"
				return res
			}
			if got != nil && got.Content == payload {
				res.RoundTripOK = true
				res.LatencyMS = time.Since(start).Milliseconds()
				return res
			}
		case <-recvTimer.C:
			res.Error = "publish accepted but ephemeral event not echoed back (timeout 6s)"
			return res
		case <-ctx.Done():
			res.Error = "context timeout waiting for echo"
			return res
		}
	}
}

func probeMQTTBroker(parent context.Context, url string) ProbeResult {
	res := ProbeResult{Kind: "mqtt", URL: url}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()

	topic := "mr1/diag/" + randomHex12()
	payload := "diag-" + randomHex12()
	recvCh := make(chan time.Time, 1)

	opts := mqtt.NewClientOptions().
		AddBroker(url).
		SetClientID("mr-diag-" + randomHex12()[:8]).
		SetCleanSession(true).
		SetConnectTimeout(8 * time.Second).
		SetAutoReconnect(false)

	client := mqtt.NewClient(opts)
	ctok := client.Connect()
	if !ctok.WaitTimeout(8*time.Second) || ctok.Error() != nil {
		if ctok.Error() != nil {
			res.Error = fmt.Sprintf("connect: %v", ctok.Error())
		} else {
			res.Error = "connect timeout"
		}
		return res
	}
	defer client.Disconnect(200)
	res.Connected = true

	stok := client.Subscribe(topic, 1, func(_ mqtt.Client, msg mqtt.Message) {
		if string(msg.Payload()) == payload {
			select {
			case recvCh <- time.Now():
			default:
			}
		}
	})
	if !stok.WaitTimeout(5*time.Second) || stok.Error() != nil {
		if stok.Error() != nil {
			res.Error = fmt.Sprintf("subscribe: %v", stok.Error())
		} else {
			res.Error = "subscribe timeout"
		}
		return res
	}

	start := time.Now()
	ptok := client.Publish(topic, 1, false, payload)
	if !ptok.WaitTimeout(5*time.Second) || ptok.Error() != nil {
		if ptok.Error() != nil {
			res.Error = fmt.Sprintf("publish: %v", ptok.Error())
		} else {
			res.Error = "publish timeout"
		}
		return res
	}
	res.WriteAccepted = true

	select {
	case recvAt := <-recvCh:
		res.RoundTripOK = true
		res.LatencyMS = recvAt.Sub(start).Milliseconds()
		return res
	case <-time.After(6 * time.Second):
		res.Error = "publish accepted but message not received back (timeout 6s)"
		return res
	case <-ctx.Done():
		res.Error = "context timeout"
		return res
	}
}
