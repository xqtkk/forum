// Package ratelimit is a small token-bucket rate limiter built on the
// standard library only.
package ratelimit

import (
	"sync"
	"time"
)

// Bucket holds up to Burst tokens and refills one token every Interval.
// Each allowed request takes one token. It is safe for concurrent use.
type Bucket struct {
	mu       sync.Mutex
	interval time.Duration
	burst    float64
	tokens   float64
	last     time.Time
}

// NewBucket returns a full bucket.
func NewBucket(interval time.Duration, burst int) *Bucket {
	return &Bucket{interval: interval, burst: float64(burst), tokens: float64(burst)}
}

// Allow reports whether a request may go ahead now.
func (b *Bucket) Allow() bool { return b.AllowAt(time.Now()) }

// AllowAt is Allow with an explicit clock, for tests.
func (b *Bucket) AllowAt(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.last.IsZero() && now.After(b.last) && b.interval > 0 {
		b.tokens += float64(now.Sub(b.last)) / float64(b.interval)
		if b.tokens > b.burst {
			b.tokens = b.burst
		}
	}
	if b.last.IsZero() || now.After(b.last) {
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
