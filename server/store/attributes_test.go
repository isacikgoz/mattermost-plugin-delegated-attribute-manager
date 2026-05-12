// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// userID is defined in owners_test.go and shared across the package's tests.

func TestAttributesStore_AddAndGet(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewAttributesStore(client)

	rec := Record{FieldID: "field-1", OwnerUserID: "owner-1"}
	require.NoError(t, store.Add(rec, nil))

	got, ok, err := store.Get("field-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "owner-1", got.OwnerUserID)

	// Adding the same field id twice fails.
	err = store.Add(rec, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
}

// TestAttributesStore_AddValidatesInsideCAS covers M-5: the validate
// callback runs inside the CAS loop, so the create can be aborted
// based on freshly-read state from another KV key (typically: caller
// is still in the global owners list).
func TestAttributesStore_AddValidatesInsideCAS(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewAttributesStore(client)

	denyErr := errors.New("caller no longer authorized")
	err := store.Add(Record{FieldID: "field-1", OwnerUserID: "owner-1"}, func() error {
		return denyErr
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, denyErr)

	// And nothing was persisted.
	records, err := store.ListAll()
	require.NoError(t, err)
	assert.Empty(t, records)
}

// TestAttributesStore_DelegateMutationsAreAtomic covers H-2 on the
// per-attribute path: concurrent AddDelegate and RemoveDelegate calls
// against the same field id from many goroutines must converge to a
// consistent delegate set with no lost updates.
func TestAttributesStore_DelegateMutationsAreAtomic(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewAttributesStore(client)

	require.NoError(t, store.Add(Record{FieldID: "field-1", OwnerUserID: "owner-1"}, nil))

	const goroutines = 4
	const delegatesPerGoroutine = 4

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < delegatesPerGoroutine; i++ {
				_, err := store.AddDelegate("field-1", userID(gid, i), nil)
				if err != nil {
					t.Errorf("AddDelegate: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	rec, ok, err := store.Get("field-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Len(t, rec.Delegates, goroutines*delegatesPerGoroutine,
		"every concurrent AddDelegate must land")

	// Now race removes against the survivors.
	const keep = 2
	wg = sync.WaitGroup{}
	for g := 0; g < goroutines; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := keep; i < delegatesPerGoroutine; i++ {
				if _, err := store.RemoveDelegate("field-1", userID(gid, i)); err != nil {
					t.Errorf("RemoveDelegate: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	rec, ok, err = store.Get("field-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Len(t, rec.Delegates, goroutines*keep)
}

// TestAttributesStore_AddDelegateValidate covers M-5 on the delegate
// path: the validate callback runs inside the CAS loop and can block
// the write if the caller has lost their owner status mid-flight.
func TestAttributesStore_AddDelegateValidate(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewAttributesStore(client)

	require.NoError(t, store.Add(Record{FieldID: "field-1", OwnerUserID: "owner-1"}, nil))

	denyErr := errors.New("caller no longer the owner")
	_, err := store.AddDelegate("field-1", "delegate-1", func() error { return denyErr })
	require.Error(t, err)
	assert.ErrorIs(t, err, denyErr)

	rec, ok, err := store.Get("field-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, rec.Delegates)
}

func TestAttributesStore_RemoveAndHasAnyDelegation(t *testing.T) {
	kv := newFakeKV()
	client, _ := newTestClient(t, kv)
	store := NewAttributesStore(client)

	require.NoError(t, store.Add(Record{FieldID: "field-1", OwnerUserID: "owner-1"}, nil))
	_, err := store.AddDelegate("field-1", "delegate-x", nil)
	require.NoError(t, err)

	hasIt, err := store.HasAnyDelegation("delegate-x")
	require.NoError(t, err)
	assert.True(t, hasIt)

	hasIt, err = store.HasAnyDelegation("nobody")
	require.NoError(t, err)
	assert.False(t, hasIt)

	require.NoError(t, store.Remove("field-1"))

	_, ok, err := store.Get("field-1")
	require.NoError(t, err)
	assert.False(t, ok)
}
