package config

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var DefaultSTUNServers = []string{
	"stun:stun.l.google.com:19302",
	"stun:stun.cloudflare.com:3478",
}

var DefaultIgnoreInterfaces = []string{
	"vEthernet",
	"Hyper-V",
	"WSL",
	"VirtualBox",
	"VMware",
	"TAP",
	"WireGuard",
	"ZeroTier",
	"Tailscale",
	"VPN",
	"Loopback",
}

type SignalConfig struct {
	NostrRelays []string `json:"nostrRelays,omitempty"`
	MQTTBrokers []string `json:"mqttBrokers,omitempty"`
}

type NetworkConfig struct {
	STUNServers      []string `json:"stunServers,omitempty"`
	IgnoreInterfaces []string `json:"ignoreInterfaces,omitempty"`
	ICEPort          int      `json:"icePort,omitempty"`
}

type TURNProviderConfig struct {
	Type       string   `json:"type"` // "metered", "static", "cloudflare"
	Enabled    bool     `json:"enabled"`
	TTLSeconds int      `json:"ttlSeconds,omitempty"`
	// Metered
	AppName string `json:"appName,omitempty"`
	APIKey  string `json:"apiKey,omitempty"`
	Region  string `json:"region,omitempty"`
	// Static
	URLs       []string `json:"urls,omitempty"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
	// Cloudflare (scaffold)
	KeyID    string `json:"keyId,omitempty"`
	APIToken string `json:"apiToken,omitempty"`
}

type TURNConfig struct {
	MonthlyBudgetMB   float64              `json:"monthlyBudgetMB,omitempty"`
	WarnAtPercent     float64              `json:"warnAtPercent,omitempty"`
	BlockWhenExceeded bool                 `json:"blockWhenExceeded,omitempty"`
	Providers         []TURNProviderConfig `json:"providers,omitempty"`
}

type Config struct {
	HostName string        `json:"hostName,omitempty"`
	Signal   SignalConfig  `json:"signal,omitempty"`
	Network  NetworkConfig `json:"network,omitempty"`
	TURN     TURNConfig    `json:"turn,omitempty"`
}

// DefaultConfig returns a Config populated with safe defaults.
func DefaultConfig() *Config {
	hn, _ := os.Hostname()
	if hn == "" {
		hn = "MiniRemote-Host"
	}
	return &Config{
		HostName: hn,
		Network: NetworkConfig{
			STUNServers:      append([]string(nil), DefaultSTUNServers...),
			IgnoreInterfaces: append([]string(nil), DefaultIgnoreInterfaces...),
		},
		TURN: TURNConfig{
			MonthlyBudgetMB:   500,
			WarnAtPercent:     80,
			BlockWhenExceeded: false,
		},
	}
}

// LoadConfig reads config.json from dir, applying defaults for missing fields.
// If config.json does not exist, DefaultConfig() is returned without error.
func LoadConfig(dir string) (*Config, error) {
	cfg := DefaultConfig()
	p := ConfigPath(dir)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %s: %w", p, err)
	}
	var loaded Config
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", p, err)
	}
	if loaded.HostName != "" {
		cfg.HostName = loaded.HostName
	}
	if len(loaded.Signal.NostrRelays) > 0 {
		cfg.Signal.NostrRelays = loaded.Signal.NostrRelays
	}
	if len(loaded.Signal.MQTTBrokers) > 0 {
		cfg.Signal.MQTTBrokers = loaded.Signal.MQTTBrokers
	}
	if len(loaded.Network.STUNServers) > 0 {
		cfg.Network.STUNServers = loaded.Network.STUNServers
	}
	if loaded.Network.IgnoreInterfaces != nil {
		cfg.Network.IgnoreInterfaces = loaded.Network.IgnoreInterfaces
	}
	if loaded.Network.ICEPort >= 40000 && loaded.Network.ICEPort <= 60000 {
		cfg.Network.ICEPort = loaded.Network.ICEPort
	}
	if loaded.TURN.MonthlyBudgetMB > 0 {
		cfg.TURN.MonthlyBudgetMB = loaded.TURN.MonthlyBudgetMB
	}
	if loaded.TURN.WarnAtPercent > 0 {
		cfg.TURN.WarnAtPercent = loaded.TURN.WarnAtPercent
	}
	cfg.TURN.BlockWhenExceeded = loaded.TURN.BlockWhenExceeded
	cfg.TURN.Providers = loaded.TURN.Providers
	return cfg, nil
}

// ShouldIgnoreInterface returns true if ifaceName matches any configured virtual adapter pattern.
func (c *Config) ShouldIgnoreInterface(ifaceName string) bool {
	low := strings.ToLower(ifaceName)
	for _, pat := range c.Network.IgnoreInterfaces {
		p := strings.ToLower(strings.TrimSpace(pat))
		if p != "" && strings.Contains(low, p) {
			return true
		}
	}
	return false
}

// EnsureDataDir ensures dir exists and is writable.
func EnsureDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create data dir %s: %w", dir, err)
	}
	testFile := filepath.Join(dir, ".write-check")
	if err := os.WriteFile(testFile, []byte("ok"), 0o600); err != nil {
		return fmt.Errorf("data dir %s not writable: %w", dir, err)
	}
	_ = os.Remove(testFile)
	return nil
}

// EnsureICEPort returns cfg.Network.ICEPort if already in 40000..60000;
// otherwise picks a random port in [40000, 60000], persists it into config.json
// without clobbering existing fields, and returns it.
func EnsureICEPort(dir string, cfg *Config) (int, error) {
	if cfg.Network.ICEPort >= 40000 && cfg.Network.ICEPort <= 60000 {
		return cfg.Network.ICEPort, nil
	}
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, err
	}
	port := 40000 + int(binary.BigEndian.Uint16(b[:])%20001)
	cfg.Network.ICEPort = port

	// Merge into existing config.json (or create a minimal one) without losing user TURN settings.
	p := ConfigPath(dir)
	doc := make(map[string]any)
	if raw, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(raw, &doc)
	}
	netObj, _ := doc["network"].(map[string]any)
	if netObj == nil {
		netObj = make(map[string]any)
	}
	netObj["icePort"] = port
	doc["network"] = netObj

	if out, err := json.MarshalIndent(doc, "", "  "); err == nil {
		_ = os.MkdirAll(dir, 0o700)
		_ = os.WriteFile(p, out, 0o600)
	}
	return port, nil
}
