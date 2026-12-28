package client

import (
	"math/rand/v2"
	"time"
)

// backoff yields exponentially growing delays with jitter, so that a restarted
// server is not hit by all its clients at the same instant.
type backoff struct {
	min, max time.Duration
	attempt  int
}

func (b *backoff) next() time.Duration {
	d := b.max
	// The shift bound keeps the duration from overflowing.
	if b.attempt < 30 && b.min<<b.attempt < b.max {
		d = b.min << b.attempt
	}
	b.attempt++
	// Half fixed, half random: spreads clients out, yet never retries at once.
	return d/2 + rand.N(d/2+1)
}

func (b *backoff) reset() { b.attempt = 0 }
