package signal

import (
	"sync"
	"time"
)

// InvalidRateLimiter bounds how many invalid/untrusted signaling envelopes Host will process per window,
// protecting CPU and logs from flood attacks while keeping Host completely silent to strangers.
type InvalidRateLimiter struct {
	mu          sync.Mutex
	maxPerSec   int
	windowStart time.Time
	count       int
}

func NewInvalidRateLimiter(maxPerSec int) *InvalidRateLimiter {
	if maxPerSec <= 0 {
		maxPerSec = 30
	}
	return &InvalidRateLimiter{
		maxPerSec:   maxPerSec,
		windowStart: time.Now(),
	}
}

// Allow returns true if within the invalid-message budget for the current 1-second window.
func (r *InvalidRateLimiter) Allow(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.windowStart) >= time.Second {
		r.windowStart = now
		r.count = 0
	}
	if r.count >= r.maxPerSec {
		return false
	}
	r.count++
	return true
}
