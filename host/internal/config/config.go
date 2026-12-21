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

const DefaultLNAProbePort = 48766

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
	LNAProbePort     int      `json:"lnaProbePort,omitempty"`
}

// EffectiveLNAProbePort returns the configured LAN LNA probe port, or DefaultLNAProbePort (48766).
func (c *Config) EffectiveLNAProbePort() int {
	if c != nil && c.Network.LNAProbePort >= 1 && c.Network.LNAProbePort <= 65535 {
		return c.Network.LNAProbePort
	}
	return DefaultLNAProbePort
}

type EncoderConfig struct {
	Preferred string  `json:"preferred,omitempty"` // "mf-hw" or "openh264"
	Reason    string  `json:"reason,omitempty"`
	BenchMs   float64 `json:"benchMs,omitempty"`
}

type UpdateConfig struct {
	AutoUpdate *bool  `json:"autoUpdate,omitempty"` // nil => default true
	Repo       string `json:"repo,omitempty"`
}

func (u UpdateConfig) IsAutoUpdateEnabled() bool {
	if u.AutoUpdate == nil {
		return true
	}
	return *u.AutoUpdate
}

type PowerConfig struct {
	NoSleepOnAC bool `json:"noSleepOnAC,omitempty"`
}

type Config struct {
	HostName string        `json:"hostName,omitempty"`
	Signal   SignalConfig  `json:"signal,omitempty"`
	Network  NetworkConfig `json:"network,omitempty"`
	Encoder  EncoderConfig `json:"encoder,omitempty"`
	Update   UpdateConfig  `json:"update,omitempty"`
	Power    PowerConfig   `json:"power,omitempty"`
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
	if loaded.Network.LNAProbePort >= 1 && loaded.Network.LNAProbePort <= 65535 {
		cfg.Network.LNAProbePort = loaded.Network.LNAProbePort
	}
	if loaded.Encoder.Preferred != "" {
		cfg.Encoder = loaded.Encoder
	}
	if loaded.Update.AutoUpdate != nil {
		cfg.Update.AutoUpdate = loaded.Update.AutoUpdate
	}
	if loaded.Update.Repo != "" {
		cfg.Update.Repo = loaded.Update.Repo
	}
	cfg.Power = loaded.Power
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

// SaveHostName updates hostName in config.json while preserving all other fields.
func SaveHostName(dir, hostName string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := ConfigPath(dir)
	rawMap := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &rawMap)
	}
	rawMap["hostName"] = hostName
	out, err := json.MarshalIndent(rawMap, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SaveEncoderChoice persists the startup encoder benchmark decision into config.json.
func SaveEncoderChoice(dir string, ec EncoderConfig) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := ConfigPath(dir)
	rawMap := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &rawMap)
	}
	rawMap["encoder"] = ec
	out, err := json.MarshalIndent(rawMap, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// SaveInstallPreferences merges hostName, autoUpdate, and noSleepOnAC into config.json
// without clobbering existing identity, signal, network, or encoder fields.
func SaveInstallPreferences(dir string, hostName string, setAutoUpdate bool, autoUpdate bool, setNoSleep bool, noSleepOnAC bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	p := ConfigPath(dir)
	rawMap := map[string]any{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &rawMap)
	}
	if strings.TrimSpace(hostName) != "" {
		rawMap["hostName"] = strings.TrimSpace(hostName)
	}
	if setAutoUpdate {
		updObj, _ := rawMap["update"].(map[string]any)
		if updObj == nil {
			updObj = map[string]any{}
		}
		updObj["autoUpdate"] = autoUpdate
		rawMap["update"] = updObj
	}
	if setNoSleep {
		pwrObj, _ := rawMap["power"].(map[string]any)
		if pwrObj == nil {
			pwrObj = map[string]any{}
		}
		pwrObj["noSleepOnAC"] = noSleepOnAC
		rawMap["power"] = pwrObj
	}
	out, err := json.MarshalIndent(rawMap, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
