package turn

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"miniremote/host/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMeteredProviderFetchAndCache(t *testing.T) {
	var hits atomic.Int32
	mockClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			if r.URL.Path != "/api/v1/turn/credentials" {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
			if r.URL.Query().Get("apiKey") != "test-key" {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader("unauthorized")),
					Header:     make(http.Header),
				}, nil
			}
			if r.URL.Query().Get("region") != "asia" {
				t.Errorf("unexpected region: %s", r.URL.Query().Get("region"))
			}
			body := `[
				{"urls":"stun:stun.relay.metered.ca:80"},
				{"urls":"turn:global.relay.metered.ca:80","username":"u1","credential":"c1"},
				{"urls":["turn:global.relay.metered.ca:443?transport=tcp","turns:global.relay.metered.ca:443?transport=tcp"],"username":"u1","credential":"c1"}
			]`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}),
	}

	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	p := &MeteredProvider{
		AppName:    "demo",
		APIKey:     "test-key",
		Region:     "asia",
		TTL:        time.Hour,
		HTTPClient: mockClient,
		Now:        func() time.Time { return now },
	}

	s1, err := p.GetICEServers(context.Background())
	if err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	if len(s1) != 3 || hits.Load() != 1 {
		t.Fatalf("unexpected first fetch: len=%d hits=%d", len(s1), hits.Load())
	}

	// Second call within cache window must not hit HTTP client
	now = now.Add(30 * time.Minute)
	s2, err := p.GetICEServers(context.Background())
	if err != nil || len(s2) != 3 || hits.Load() != 1 {
		t.Fatalf("expected cached response: len=%d hits=%d err=%v", len(s2), hits.Load(), err)
	}

	// After 80% of 1h (48m), should refresh
	now = now.Add(25 * time.Minute)
	_, err = p.GetICEServers(context.Background())
	if err != nil || hits.Load() != 2 {
		t.Fatalf("expected cache refresh: hits=%d err=%v", hits.Load(), err)
	}
}

func TestManagerFallbackAndBudgetBlock(t *testing.T) {
	failClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Body:       io.NopCloser(strings.NewReader("boom")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	pFail := &MeteredProvider{AppName: "x", APIKey: "k", HTTPClient: failClient}
	pStatic := &StaticProvider{
		URLs:       []string{"turn:global.relay.metered.ca:80", "turns:global.relay.metered.ca:443?transport=tcp"},
		Username:   "u",
		Credential: "p",
	}

	mgr := NewManagerWithProviders([]Provider{pFail, pStatic}, false, nil)
	servers := mgr.GetICEServers(context.Background(), config.DefaultSTUNServers, nil)
	if len(servers) != 3 {
		t.Fatalf("expected fallback to static provider (3 entries), got %d: %+v", len(servers), servers)
	}

	mgrBlocked := NewManagerWithProviders([]Provider{pStatic}, true, nil)
	exceeded := &config.UsageSnapshot{UsedMB: 550, BudgetMB: 500, Exceeded: true}
	serversBlocked := mgrBlocked.GetICEServers(context.Background(), config.DefaultSTUNServers, exceeded)
	if len(serversBlocked) != 2 {
		t.Fatalf("expected only 2 STUN servers when budget exceeded, got %d", len(serversBlocked))
	}
}
