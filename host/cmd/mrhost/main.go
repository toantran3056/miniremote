package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/mdp/qrterminal/v3"

	"miniremote/host/internal/encode"
	"miniremote/host/internal/identity"
	mrsig "miniremote/host/internal/signal"
)

const appVersion = "0.1.0-dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "version":
		runVersion()
	case "diag":
		runDiag(os.Args[2:])
	case "run-console":
		runConsole(os.Args[2:])
	case "service", "agent", "tray", "install", "uninstall", "pair":
		fmt.Printf("subcommand %q is scheduled for a later phase\n", os.Args[1])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Usage: mrhost <service|agent|tray|install|uninstall|pair|run-console|diag|version> [flags]")
}

func runVersion() {
	fmt.Printf("mrhost %s\n", appVersion)
	if dll, err := encode.FindOpenH264DLL(); err == nil {
		if ver, err := encode.QueryOpenH264Version(dll); err == nil {
			fmt.Printf("openh264 %s (%s)\n", ver.String(), ver.DLLPath)
		} else {
			fmt.Printf("openh264 error: %v\n", err)
		}
	} else {
		fmt.Printf("openh264: %v\n", err)
	}
}

func runDiag(args []string) {
	fs := flag.NewFlagSet("diag", flag.ExitOnError)
	checkSignal := fs.Bool("signal", false, "probe Nostr relays (kind 25050) and MQTT brokers live")
	nostrCSV := fs.String("nostr-relays", "", "comma-separated Nostr relay URLs (overrides defaults)")
	mqttCSV := fs.String("mqtt-brokers", "", "comma-separated MQTT WSS broker URLs (overrides defaults)")
	_ = fs.Parse(args)

	fmt.Printf("mrhost %s diagnostics\n", appVersion)
	dll, err := encode.FindOpenH264DLL()
	if err != nil {
		fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
		os.Exit(1)
	}
	ver, err := encode.QueryOpenH264Version(dll)
	if err != nil {
		fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
		os.Exit(1)
	}
	fmt.Printf("openh264: OK (version %s, path %s)\n", ver.String(), ver.DLLPath)

	if !*checkSignal {
		return
	}

	nostrList := mrsig.DefaultNostrRelays
	if *nostrCSV != "" {
		nostrList = splitCSV(*nostrCSV)
	}
	mqttList := mrsig.DefaultMQTTBrokers
	if *mqttCSV != "" {
		mqttList = splitCSV(*mqttCSV)
	}

	fmt.Printf("\nProbing %d Nostr relays (ephemeral kind %d) and %d MQTT brokers...\n\n",
		len(nostrList), mrsig.NostrEphemeralKind, len(mqttList))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	results := mrsig.RunSignalDiag(ctx, nostrList, mqttList)

	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "TYPE\tURL\tWRITE\tECHO\tRTT(ms)\tERROR")
	fmt.Fprintln(tw, "----\t---\t-----\t----\t-------\t-----")
	okCount := 0
	for _, r := range results {
		writeStr := "NO"
		if r.WriteAccepted {
			writeStr = "OK"
		}
		echoStr := "NO"
		rttStr := "-"
		if r.RoundTripOK {
			echoStr = "OK"
			rttStr = fmt.Sprintf("%d", r.LatencyMS)
			okCount++
		}
		errStr := r.Error
		if errStr == "" {
			errStr = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Kind, r.URL, writeStr, echoStr, rttStr, errStr)
	}
	_ = tw.Flush()
	fmt.Printf("\nSummary: %d/%d endpoints passed full write+echo round-trip.\n", okCount, len(results))
}

func runConsole(args []string) {
	fs := flag.NewFlagSet("run-console", flag.ExitOnError)
	signalOnly := fs.Bool("signal-only", false, "run Phase 1 signaling ping-pong server only")
	hostName := fs.String("name", "", "display name for this host (default: hostname)")
	disableCSV := fs.String("disable-relay", "", "comma-separated relay/broker URLs to exclude")
	noNostr := fs.Bool("no-nostr", false, "disable all Nostr relays")
	noMQTT := fs.Bool("no-mqtt", false, "disable all MQTT brokers")
	verbose := fs.Bool("verbose", false, "enable debug logging")
	_ = fs.Parse(args)

	if !*signalOnly {
		fmt.Println("In Phase 1, please run with --signal-only")
		os.Exit(1)
	}

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	name := *hostName
	if name == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			name = hn
		} else {
			name = "MiniRemote-Host"
		}
	}

	id, err := identity.Generate()
	if err != nil {
		logger.Error("failed to generate identity", "err", err)
		os.Exit(1)
	}
	pairToken, err := identity.RandomToken16()
	if err != nil {
		logger.Error("failed to generate pair token", "err", err)
		os.Exit(1)
	}
	pairExp := time.Now().Add(10 * time.Minute).Unix()
	pairCode, err := identity.EncodePairingCode(identity.PairingCode{
		V:           1,
		Name:        name,
		HostSignPub: id.SignPubB64(),
		HostBoxPub:  id.BoxPubB64(),
		PairToken:   pairToken,
		Exp:         pairExp,
	})
	if err != nil {
		logger.Error("failed to encode pairing code", "err", err)
		os.Exit(1)
	}

	disabled := map[string]bool{}
	for _, u := range splitCSV(*disableCSV) {
		disabled[u] = true
	}

	var nostrRelays []string
	if !*noNostr {
		for _, u := range mrsig.DefaultNostrRelays {
			if !disabled[u] {
				nostrRelays = append(nostrRelays, u)
			}
		}
	}
	var mqttBrokers []string
	if !*noMQTT {
		for _, u := range mrsig.DefaultMQTTBrokers {
			if !disabled[u] {
				mqttBrokers = append(mqttBrokers, u)
			}
		}
	}

	fmt.Println("============================================================")
	fmt.Printf("MiniRemote Host (Phase 1 --signal-only)\n")
	fmt.Printf("Host Name : %s\n", name)
	fmt.Printf("Host ID   : %s\n", id.HostID())
	fmt.Printf("Topic     : %s\n", id.Topic())
	fmt.Printf("Expires   : %s (10m)\n", time.Unix(pairExp, 0).Format(time.RFC3339))
	fmt.Println("------------------------------------------------------------")
	fmt.Printf("Pairing Code (paste into debug-signal.html):\n%s\n", pairCode)
	fmt.Println("------------------------------------------------------------")
	fmt.Println("QR Code (scan from phone in debug-signal.html):")
	qrterminal.GenerateHalfBlock(pairCode, qrterminal.L, os.Stdout)
	fmt.Println("============================================================")

	// In-memory allowlist for this Phase 1 console session.
	var (
		mu          sync.RWMutex
		trusted     = map[string][32]byte{}
		tokenUsed   = false
		hostTopic   = id.Topic()
	)

	verifier := mrsig.NewVerifier(id, func(pub string) ([32]byte, bool) {
		mu.RLock()
		defer mu.RUnlock()
		k, ok := trusted[pub]
		return k, ok
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var mux *mrsig.Multiplexer
	mux = mrsig.NewMultiplexer(mrsig.MuxConfig{
		NostrRelays:   nostrRelays,
		MQTTBrokers:   mqttBrokers,
		NostrSec:      id.NostrSec,
		NostrSubTopic: hostTopic,
		MQTTSubTopics: []string{mrsig.MQTTTopicHostIn(hostTopic)},
		Logger:        logger,
		OnStatusChange: func(st mrsig.EndpointStatus) {
			if st.LastError != "" {
				logger.Info("transport status", "kind", st.Kind, "url", st.URL, "state", st.State, "err", st.LastError)
			} else {
				logger.Info("transport status", "kind", st.Kind, "url", st.URL, "state", st.State)
			}
		},
		OnMessage: func(d mrsig.Delivery) {
			plain, isTrusted, err := verifier.Open(d.Envelope)
			if err != nil {
				logger.Debug("dropped invalid/untrusted envelope", "via", d.SourceKind, "url", d.SourceURL, "err", err)
				return
			}

			var base struct {
				Type       string `json:"type"`
				PairToken  string `json:"pairToken"`
				DeviceName string `json:"deviceName"`
				CtrlBoxPub string `json:"ctrlBoxPub"`
				SentAt     int64  `json:"sentAt"`
				Seq        int    `json:"seq"`
			}
			if err := json.Unmarshal(plain, &base); err != nil {
				logger.Debug("malformed plaintext json", "err", err)
				return
			}

			ctrlTopic := identity.TopicFromPubB64(d.Envelope.From)
			mqttReplyTopic := mrsig.MQTTTopicControllerIn(hostTopic, ctrlTopic)

			switch base.Type {
			case "pair":
				mu.Lock()
				alreadyTrusted := false
				if _, ok := trusted[d.Envelope.From]; ok {
					alreadyTrusted = true
				}
				validTok := !tokenUsed && time.Now().Unix() <= pairExp && base.PairToken == pairToken
				var replyPayload []byte
				var peerBox [32]byte
				if alreadyTrusted || validTok {
					pk, decErr := identity.DecodePubKey32(base.CtrlBoxPub)
					if decErr == nil {
						trusted[d.Envelope.From] = pk
						peerBox = pk
						tokenUsed = true
						replyPayload, _ = json.Marshal(map[string]any{
							"type":     "paired",
							"ok":       true,
							"hostName": name,
						})
						logger.Info("controller paired", "device", base.DeviceName, "via", d.SourceKind, "url", d.SourceURL)
					}
				} else {
					logger.Warn("rejected pair attempt (invalid/expired/used token)", "device", base.DeviceName)
				}
				mu.Unlock()

				if len(replyPayload) > 0 {
					replyEnv, err := mrsig.SealEnvelope(id, d.Envelope.From, peerBox, replyPayload, nil)
					if err == nil {
						_, _ = mux.Publish(ctx, ctrlTopic, mqttReplyTopic, replyEnv)
					}
				}

			case "ping":
				if !isTrusted {
					return
				}
				mu.RLock()
				peerBox, ok := trusted[d.Envelope.From]
				mu.RUnlock()
				if !ok {
					return
				}
				pongPayload, _ := json.Marshal(map[string]any{
					"type":   "pong",
					"sentAt": base.SentAt,
					"seq":    base.Seq,
					"hostTs": time.Now().UnixMilli(),
					"rxKind": d.SourceKind,
					"rxUrl":  d.SourceURL,
				})
				replyEnv, err := mrsig.SealEnvelope(id, d.Envelope.From, peerBox, pongPayload, nil)
				if err != nil {
					logger.Warn("seal pong failed", "err", err)
					return
				}
				n, err := mux.Publish(ctx, ctrlTopic, mqttReplyTopic, replyEnv)
				if err != nil {
					logger.Warn("publish pong failed", "err", err)
					return
				}
				logger.Info("ping -> pong", "seq", base.Seq, "rxVia", d.SourceKind, "rxUrl", d.SourceURL, "txCount", n)
			}
		},
	})

	mux.Start(ctx)
	defer mux.Stop()

	// Presence heartbeat: strictly capped at once per 30 seconds to avoid spamming relays.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				presEnv, err := mrsig.SealEnvelope(id, "", id.BoxPub, []byte(`{"type":"presence"}`), nil)
				if err != nil {
					continue
				}
				n, err := mux.Publish(ctx, hostTopic, mrsig.MQTTTopicPresence(hostTopic), presEnv)
				if err != nil {
					logger.Debug("presence skipped (no connected transports)")
				} else {
					logger.Debug("presence heartbeat sent", "transports", n)
				}
			}
		}
	}()

	logger.Info("signaling host listening; press Ctrl+C to stop")
	<-ctx.Done()
	logger.Info("shutting down signaling host...")
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
