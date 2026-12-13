package api

import (
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	rateLimiterStaleTTL    = 5 * time.Minute
	rateLimiterSweepEvery  = 256
	rateLimiterSweepMaxMap = 1024
)

type ipBucket struct {
	tokens float64
	last   time.Time
}

// ipRateLimiter is a lightweight, race-free per-IP token bucket limiter.
type ipRateLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	calls   uint64
	buckets map[string]ipBucket
}

func newIPRateLimiter(rpm int) *ipRateLimiter {
	if rpm <= 0 {
		return nil
	}
	burst := float64(rpm)
	return &ipRateLimiter{
		rate:    burst / 60.0,
		burst:   burst,
		buckets: make(map[string]ipBucket),
	}
}

func (l *ipRateLimiter) allow(ip string, now time.Time) (bool, int) {
	if l == nil {
		return true, 0
	}
	if ip == "" {
		ip = "unknown"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls++
	if l.calls%rateLimiterSweepEvery == 0 || len(l.buckets) > rateLimiterSweepMaxMap {
		cutoff := now.Add(-rateLimiterStaleTTL)
		for k, b := range l.buckets {
			if b.last.Before(cutoff) {
				delete(l.buckets, k)
			}
		}
	}

	b, ok := l.buckets[ip]
	if !ok {
		b = ipBucket{tokens: l.burst, last: now}
	} else {
		elapsed := now.Sub(b.last).Seconds()
		if elapsed > 0 {
			b.tokens = min(l.burst, b.tokens+elapsed*l.rate)
		}
		b.last = now
	}

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		l.buckets[ip] = b
		return true, 0
	}

	l.buckets[ip] = b
	retryAfter := max(1, int(math.Ceil((1.0-b.tokens)/l.rate)))
	return false, retryAfter
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
