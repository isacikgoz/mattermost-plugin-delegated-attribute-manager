// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// RateLimiter implements a per-user token bucket. The defaults
// (5 events / sec, burst 10) are generous enough for normal
// interactive UI use but blunt the easiest spam vectors: scripted
// owner/delegate enumeration, brute-force attribute creation, etc.
//
// Buckets are kept in memory and pruned after an idle period to bound
// memory usage. The bucket map only grows past `pruneThreshold`
// before the next allow call sweeps idle entries; this keeps the
// happy-path Allow() fast (one map lookup, one Allow() on a small
// `*rate.Limiter`) while still bounding memory in the presence of
// many short-lived users.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    rate.Limit
	burst   int
	idle    time.Duration
	prune   int
	timeNow func() time.Time // overridable in tests
}

type bucket struct {
	limiter *rate.Limiter
	seen    time.Time
}

// NewRateLimiter returns a limiter with the production defaults.
func NewRateLimiter() *RateLimiter {
	return newRateLimiter(5, 10, 10*time.Minute, 256, time.Now)
}

// newRateLimiter is the parameterized constructor used by tests.
func newRateLimiter(perSecond rate.Limit, burst int, idle time.Duration, pruneAt int, now func() time.Time) *RateLimiter {
	return &RateLimiter{
		buckets: make(map[string]*bucket),
		rate:    perSecond,
		burst:   burst,
		idle:    idle,
		prune:   pruneAt,
		timeNow: now,
	}
}

// Allow records one event for userID and returns true if it was
// admitted by the bucket. Empty user ids are admitted unconditionally
// (the caller is responsible for upstream auth).
func (r *RateLimiter) Allow(userID string) bool {
	if userID == "" {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.timeNow()
	b, ok := r.buckets[userID]
	if !ok {
		b = &bucket{limiter: rate.NewLimiter(r.rate, r.burst)}
		r.buckets[userID] = b
	}
	b.seen = now

	if len(r.buckets) > r.prune {
		for id, e := range r.buckets {
			if now.Sub(e.seen) > r.idle {
				delete(r.buckets, id)
			}
		}
	}

	return b.limiter.AllowN(now, 1)
}
