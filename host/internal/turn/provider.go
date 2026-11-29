package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"miniremote/host/internal/config"
)

// ICEServer matches standard WebRTC RTCIceServer JSON (urls always normalized to []string).
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// ToPion converts ICEServer to pion/webrtc/v4.ICEServer.
func (s ICEServer) ToPion() webrtc.ICEServer {
	out := webrtc.ICEServer{
		URLs:       append([]string(nil), s.URLs...),
		Username:   s.Username,
		Credential: s.Credential,
	}
	if s.Credential != "" {
		out.CredentialType = webrtc.ICECredentialTypePassword
	}
	return out
}

// Provider supplies TURN/STUN ICE servers.
type Provider interface {
	Name() string
	GetICEServers(ctx context.Context) ([]ICEServer, error)
}

// meteredRawServer handles Metered.ca's response where "urls" can be a string or []string.
type meteredRawServer struct {
	URLs       json.RawMessage `json:"urls"`
	Username   string          `json:"username,omitempty"`
	Credential string          `json:"credential,omitempty"`
}

// MeteredProvider fetches dynamic TURN credentials from Metered.ca REST API
// (GET https://<appName>.metered.live/api/v1/turn/credentials?apiKey=...&region=...).
type MeteredProvider struct {
	AppName    string
	APIKey     string
	Region     string
	TTL        time.Duration
	BaseURL    string // optional override for unit testing
	HTTPClient *http.Client
	Now        func() time.Time

	mu        sync.Mutex
	cached    []ICEServer
	expiresAt time.Time
}

func (p *MeteredProvider) Name() string { return "metered" }

func (p *MeteredProvider) endpointURL() (string, error) {
	if strings.TrimSpace(p.APIKey) == "" {
		return "", errors.New("metered apiKey is empty")
	}
	var base string
	if p.BaseURL != "" {
		base = strings.TrimRight(p.BaseURL, "/")
	} else {
		host := strings.TrimSpace(p.AppName)
		if host == "" {
			return "", errors.New("metered appName is empty")
		}
		host = strings.TrimPrefix(host, "https://")
		host = strings.TrimPrefix(host, "http://")
		host = strings.TrimRight(host, "/")
		if !strings.Contains(host, ".") {
			host = host + ".metered.live"
		}
		base = "https://" + host
	}
	q := url.Values{}
	q.Set("apiKey", p.APIKey)
	if strings.TrimSpace(p.Region) != "" {
		q.Set("region", strings.TrimSpace(p.Region))
	}
	return base + "/api/v1/turn/credentials?" + q.Encode(), nil
}

func (p *MeteredProvider) GetICEServers(ctx context.Context) ([]ICEServer, error) {
	nowFn := p.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	p.mu.Lock()
	if len(p.cached) > 0 && now.Before(p.expiresAt) {
		out := append([]ICEServer(nil), p.cached...)
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	ep, err := p.endpointURL()
	if err != nil {
		return nil, err
	}

	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
	if err != nil {
		return nil, errors.New("failed to build metered request")
	}
	resp, err := client.Do(req)
	if err != nil {
		// Never include ep (which contains apiKey) in returned error!
		return nil, errors.New("metered API request failed (network/timeout)")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metered API returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, fmt.Errorf("read metered response: %w", err)
	}

	var rawList []meteredRawServer
	if err := json.Unmarshal(body, &rawList); err != nil {
		return nil, fmt.Errorf("parse metered JSON: %w", err)
	}

	servers := make([]ICEServer, 0, len(rawList))
	for _, r := range rawList {
		urls, err := parseURLsField(r.URLs)
		if err != nil || len(urls) == 0 {
			continue
		}
		servers = append(servers, ICEServer{
			URLs:       urls,
			Username:   r.Username,
			Credential: r.Credential,
		})
	}
	if len(servers) == 0 {
		return nil, errors.New("metered API returned empty iceServers list")
	}

	ttl := p.TTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	// Refresh proactively at 80% of TTL.
	cacheDur := time.Duration(float64(ttl) * 0.8)
	if cacheDur < 30*time.Second {
		cacheDur = 30 * time.Second
	}

	p.mu.Lock()
	p.cached = append([]ICEServer(nil), servers...)
	p.expiresAt = now.Add(cacheDur)
	p.mu.Unlock()

	return servers, nil
}

func parseURLsField(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		if strings.TrimSpace(single) == "" {
			return nil, nil
		}
		return []string{single}, nil
	}
	var multi []string
	if err := json.Unmarshal(raw, &multi); err == nil {
		return multi, nil
	}
	return nil, errors.New("invalid urls field")
}

// StaticProvider returns pre-configured TURN URLs and credentials.
type StaticProvider struct {
	URLs       []string
	Username   string
	Credential string
}

func (p *StaticProvider) Name() string { return "static" }

func (p *StaticProvider) GetICEServers(_ context.Context) ([]ICEServer, error) {
	if len(p.URLs) == 0 {
		return nil, errors.New("static TURN provider has no urls")
	}
	return []ICEServer{{
		URLs:       append([]string(nil), p.URLs...),
		Username:   p.Username,
		Credential: p.Credential,
	}}, nil
}

// CloudflareProvider is a scaffold for future Cloudflare Realtime TURN integration.
type CloudflareProvider struct {
	KeyID    string
	APIToken string
	TTL      time.Duration
}

func (p *CloudflareProvider) Name() string { return "cloudflare" }

func (p *CloudflareProvider) GetICEServers(_ context.Context) ([]ICEServer, error) {
	return nil, errors.New("cloudflare TURN provider is scaffolded but not enabled yet")
}

// Manager coordinates multiple TURN providers in priority order with fallback.
type Manager struct {
	providers         []Provider
	blockWhenExceeded bool
	logger            *slog.Logger
}

// NewManager builds a Manager from config.TURNConfig.
func NewManager(cfg config.TURNConfig, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	m := &Manager{
		blockWhenExceeded: cfg.BlockWhenExceeded,
		logger:            logger,
	}
	for _, pc := range cfg.Providers {
		if !pc.Enabled {
			continue
		}
		ttl := time.Duration(pc.TTLSeconds) * time.Second
		switch strings.ToLower(strings.TrimSpace(pc.Type)) {
		case "metered":
			m.providers = append(m.providers, &MeteredProvider{
				AppName: pc.AppName,
				APIKey:  pc.APIKey,
				Region:  pc.Region,
				TTL:     ttl,
			})
		case "static":
			m.providers = append(m.providers, &StaticProvider{
				URLs:       pc.URLs,
				Username:   pc.Username,
				Credential: pc.Credential,
			})
		case "cloudflare":
			m.providers = append(m.providers, &CloudflareProvider{
				KeyID:    pc.KeyID,
				APIToken: pc.APIToken,
				TTL:      ttl,
			})
		default:
			logger.Warn("ignoring unknown TURN provider type", "type", pc.Type)
		}
	}
	return m
}

// NewManagerWithProviders constructs a Manager directly (used in tests).
func NewManagerWithProviders(providers []Provider, blockWhenExceeded bool, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		providers:         providers,
		blockWhenExceeded: blockWhenExceeded,
		logger:            logger,
	}
}

// Providers returns the active configured providers (for diagnostics).
func (m *Manager) Providers() []Provider {
	return m.providers
}

// GetICEServers merges default STUN servers and all working TURN providers' servers.
// Provider failures are logged and skipped without breaking the connection.
func (m *Manager) GetICEServers(ctx context.Context, stunURLs []string, usage *config.UsageSnapshot) []ICEServer {
	out := make([]ICEServer, 0, len(stunURLs)+6)
	seenURL := make(map[string]bool)

	for _, u := range stunURLs {
		u = strings.TrimSpace(u)
		if u == "" || seenURL[u] {
			continue
		}
		seenURL[u] = true
		out = append(out, ICEServer{URLs: []string{u}})
	}

	if m.blockWhenExceeded && usage != nil && usage.Exceeded {
		m.logger.Warn("TURN monthly budget exceeded and blockWhenExceeded=true; omitting TURN servers",
			"usedMB", fmt.Sprintf("%.1f", usage.UsedMB), "budgetMB", usage.BudgetMB)
		return out
	}

	for _, p := range m.providers {
		servers, err := p.GetICEServers(ctx)
		if err != nil {
			m.logger.Warn("TURN provider failed; skipping", "provider", p.Name(), "err", err)
			continue
		}
		for _, srv := range servers {
			filtered := make([]string, 0, len(srv.URLs))
			for _, u := range srv.URLs {
				u = strings.TrimSpace(u)
				if u == "" || seenURL[u] {
					continue
				}
				seenURL[u] = true
				filtered = append(filtered, u)
			}
			if len(filtered) > 0 {
				out = append(out, ICEServer{
					URLs:       filtered,
					Username:   srv.Username,
					Credential: srv.Credential,
				})
			}
		}
	}
	return out
}

// ToPionList converts a slice of ICEServer to []webrtc.ICEServer.
func ToPionList(in []ICEServer) []webrtc.ICEServer {
	out := make([]webrtc.ICEServer, len(in))
	for i, s := range in {
		out[i] = s.ToPion()
	}
	return out
}
