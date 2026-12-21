package webui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// DefaultControllerPort is the fixed loopback port for the built-in Windows Controller app
// so IndexedDB origin (http://127.0.0.1:48765) stays stable across restarts.
const DefaultControllerPort = 48765

const embeddedCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"connect-src 'self' wss://nos.lol wss://nostr.mom wss://relay.snort.social wss://relay.primal.net " +
	"wss://broker.emqx.io:8084 wss://broker.hivemq.com:8884 wss://test.mosquitto.org:8081 ws://127.0.0.1:* http://*:48766; " +
	"img-src 'self' data: blob:; media-src 'self' blob:; worker-src 'self' blob:; object-src 'none'; base-uri 'none'"

//go:embed all:dist
var embeddedFS embed.FS

// Server serves the embedded Web Controller at http://127.0.0.1:<port>/app/ (loopback only).
type Server struct {
	addr     string
	srv      *http.Server
	mu       sync.RWMutex
	udpMuxSt any
}

// Start starts the loopback-only embedded Controller HTTP server.
// hostAPI (optional) is the token-protected "this computer" management API (localui.APIHandler),
// mounted at /app/host/api/... so the unified app can manage the local Host from the same origin.
func Start(port int, selfHostSignPub string, hostAPI http.Handler) (*Server, error) {
	if port <= 0 {
		port = DefaultControllerPort
	}
	sub, err := fs.Sub(embeddedFS, "dist")
	if err != nil {
		return nil, fmt.Errorf("webui sub fs: %w", err)
	}

	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("webui listen 127.0.0.1:%d: %w", port, err)
	}
	addr := ln.Addr().String()
	fileSrv := http.StripPrefix("/app/", http.FileServer(http.FS(sub)))

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/app" {
			http.Redirect(w, r, "/app/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	s := &Server{addr: addr}
	mux.HandleFunc("/app/api/self-host", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		resp := map[string]any{
			"hostSignPub": selfHostSignPub,
		}
		s.mu.RLock()
		st := s.udpMuxSt
		s.mu.RUnlock()
		if st != nil {
			resp["udpMux"] = st
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	if hostAPI != nil {
		mux.Handle("/app/host/api/", http.StripPrefix("/app/host", hostAPI))
	}
	mux.Handle("/app/", fileSrv)

	s.srv = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Strict Host header check (prevents DNS rebinding)
			if r.Host != addr && r.Host != strings.Replace(addr, "127.0.0.1", "localhost", 1) {
				http.Error(w, "Forbidden: invalid Host header", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" &&
				origin != "http://"+addr &&
				origin != "http://"+strings.Replace(addr, "127.0.0.1", "localhost", 1) {
				http.Error(w, "Forbidden: invalid Origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Security-Policy", embeddedCSP)
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Cache-Control", "no-store")
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

func (s *Server) Addr() string { return s.addr }
func (s *Server) URL() string  { return fmt.Sprintf("http://%s/app/", s.addr) }

// SetUDPMuxStatus updates the live fixed-UDPMux status reported on /app/api/self-host.
func (s *Server) SetUDPMuxStatus(st any) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.udpMuxSt = st
	s.mu.Unlock()
}

func (s *Server) Close() {
	if s == nil || s.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
}
