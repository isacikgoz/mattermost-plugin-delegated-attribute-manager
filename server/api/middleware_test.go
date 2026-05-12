// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRequireSession_Unauthenticated covers the basic auth gate:
// requests without `Mattermost-User-Id` are rejected with 401.
func TestRequireSession_Unauthenticated(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil) // no auth header
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// TestLimitBody_RejectsOversize covers M-1: a request body larger
// than `maxBodyBytes` (1 MiB) is rejected. We make the caller an
// attribute owner so the create handler actually progresses to
// reading the body (otherwise the 403 owner gate would short-circuit
// and we'd never trip the limit).
//
// The exact status code depends on which layer first notices the
// overflow (json.Decoder might surface a Read error as 400; the
// explicit MaxBytesReader returns 413). The contract under test is
// "oversize bodies never succeed" -- we assert against any 4xx.
func TestLimitBody_RejectsOversize(t *testing.T) {
	deps := newFakeDeps(t)
	const callerID = "owner1234567890123456789012"
	_, err := deps.owners.Add(callerID)
	require.NoError(t, err)

	api := New(deps)

	// 2 MiB of well-formed JSON (an array of "x" strings).
	var buf bytes.Buffer
	buf.WriteByte('[')
	for buf.Len() < (2 << 20) {
		if buf.Len() > 1 {
			buf.WriteByte(',')
		}
		buf.WriteString(`"x"`)
	}
	buf.WriteByte(']')

	req := httptest.NewRequest(http.MethodPost, "/api/v1/attributes", &buf)
	req.Header.Set("Mattermost-User-Id", callerID)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	assert.True(t, rec.Code >= 400 && rec.Code < 500,
		"oversize body must produce a 4xx status, got %d (body: %s)", rec.Code, rec.Body.String())
}

// TestRateLimit_BurstThenBlock covers M-3: a tight burst of
// requests from the same caller eventually trips the token bucket
// and starts returning 429.
func TestRateLimit_BurstThenBlock(t *testing.T) {
	limiter := newRateLimiter(1, 3, time.Hour, 256, time.Now)

	const userID = "user1"
	allowed := 0
	for i := 0; i < 10; i++ {
		if limiter.Allow(userID) {
			allowed++
		}
	}
	// Burst is 3 and refill rate is 1/sec; in this tight loop we
	// should see exactly the burst go through.
	assert.Equal(t, 3, allowed,
		"only the configured burst should fit in a tight loop")

	// A different user gets their own bucket.
	assert.True(t, limiter.Allow("user2"))
}

// TestRateLimit_HTTPReturns429 wires the limiter through the full
// router and checks the public contract: we return
// 429 Too Many Requests after the burst is exhausted.
func TestRateLimit_HTTPReturns429(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	// Replace the real limiter with a tight test one so the test is
	// deterministic and fast.
	api.limiter = newRateLimiter(1, 2, time.Hour, 256, time.Now)

	const callerID = "user11111111111111111111111"

	mk := func() *httptest.ResponseRecorder {
		req := asAuthenticated(http.MethodGet, "/api/v1/me", callerID, nil)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}

	// Burst of 2 succeeds.
	require.Equal(t, http.StatusOK, mk().Code)
	require.Equal(t, http.StatusOK, mk().Code)

	// Third call from the same user gets rate-limited.
	assert.Equal(t, http.StatusTooManyRequests, mk().Code)
}
