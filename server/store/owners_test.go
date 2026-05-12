// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnersStore_AddRemoveList(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewOwnersStore(client)

	// Initial state is empty.
	owners, err := store.List()
	require.NoError(t, err)
	assert.Empty(t, owners)

	// Add is idempotent and produces a sorted, deduplicated set.
	for _, id := range []string{"u1", "u2", "u1"} {
		_, err := store.Add(id)
		require.NoError(t, err)
	}
	owners, err = store.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"u1", "u2"}, owners)

	// Contains is consistent with List.
	got, err := store.Contains("u1")
	require.NoError(t, err)
	assert.True(t, got)

	got, err = store.Contains("u3")
	require.NoError(t, err)
	assert.False(t, got)

	// Remove is idempotent.
	_, err = store.Remove("u1")
	require.NoError(t, err)
	_, err = store.Remove("u1")
	require.NoError(t, err)
	owners, err = store.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"u2"}, owners)
}

// TestOwnersStore_ConcurrentMutationsConverge covers H-2: concurrent
// owner additions and removals from multiple goroutines (simulating
// multiple cluster nodes) must all converge to a consistent state. A
// non-CAS write would silently lose updates here; the
// SetAtomicWithRetries loop must reconcile them.
//
// We keep the contention modest because pluginapi caps the CAS loop
// at a fixed number of retries -- the goal is to prove the mechanism
// is correct, not to stress-test the retry budget.
func TestOwnersStore_ConcurrentMutationsConverge(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewOwnersStore(client)

	const goroutines = 4
	const opsPerGoroutine = 8

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < opsPerGoroutine; i++ {
				if _, err := store.Add(userID(gid, i)); err != nil {
					t.Errorf("Add: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	owners, err := store.List()
	require.NoError(t, err)
	assert.Len(t, owners, goroutines*opsPerGoroutine,
		"every concurrent Add must land in the persisted set")

	// Race deletes against the latter half of inserts. The end-state
	// must equal exactly the surviving inserts -- any lost-update bug
	// surfaces here as drift from the expected count.
	const keep = opsPerGoroutine / 2
	wg = sync.WaitGroup{}
	for g := 0; g < goroutines; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := keep; i < opsPerGoroutine; i++ {
				if _, err := store.Remove(userID(gid, i)); err != nil {
					t.Errorf("Remove: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	owners, err = store.List()
	require.NoError(t, err)
	assert.Len(t, owners, goroutines*keep)
}

// userID returns a globally unique user id for the given goroutine
// and per-goroutine iteration. Using fmt.Sprintf keeps the values
// readable in failure output.
func userID(g, i int) string {
	return fmt.Sprintf("g%d-i%d", g, i)
}

// TestOwnersStore_PersistsCanonicalForm ensures the on-disk shape is
// always sorted and deduplicated regardless of the order callers
// passed values in. This makes audit log diffs deterministic.
func TestOwnersStore_PersistsCanonicalForm(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewOwnersStore(client)

	for _, id := range []string{"zeta", "alpha", "alpha", "beta"} {
		_, err := store.Add(id)
		require.NoError(t, err)
	}

	persisted := decodeOwners(t, kv.get(ownersKey))
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, persisted)
}
