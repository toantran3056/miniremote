package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"miniremote/host/internal/lnaprobe"
)

// Loopback-only test server wrapping the real lnaprobe.NewHandler for Playwright E2E.
// Production Host uses lnaprobe.Start, which strictly refuses loopback/wildcard/public IPv4.
func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: lnaprobe-e2e <addr> <allowed-origin>")
		os.Exit(2)
	}
	addr := os.Args[1]
	origin := os.Args[2]
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", addr, err)
		os.Exit(1)
	}
	baseHandler := lnaprobe.NewHandler(lnaprobe.Options{
		AllowedOrigins: append(append([]string(nil), lnaprobe.DefaultAllowedOrigins...), origin),
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == lnaprobe.ProbePath {
			fmt.Printf("PROBE %s %s origin=%q\n", r.Method, r.URL.Path, r.Header.Get("Origin"))
			_ = os.Stdout.Sync()
		}
		baseHandler.ServeHTTP(w, r)
	})
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 3 * time.Second,
	}
	fmt.Printf("LISTENING %s\n", ln.Addr().String())
	_ = os.Stdout.Sync()

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		_ = srv.Close()
	}()
	_ = srv.Serve(ln)
}
