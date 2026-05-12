// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mattermost/mattermost/server/public/pluginapi"
)

// ownersKey is the KV key under which the global attribute-owner set
// is persisted. A single key keeps reads cheap and lets us treat
// owner-set transitions atomically through KV CAS.
const ownersKey = "attribute_owners"

// OwnersStore tracks which Mattermost users have been promoted to
// "attribute owner" status by a system administrator. The owner role
// is a precondition for creating CPA fields and editing fields the
// user already created -- delegation is tracked separately.
type OwnersStore struct {
	client *pluginapi.Client
}

func NewOwnersStore(client *pluginapi.Client) *OwnersStore {
	return &OwnersStore{client: client}
}

// List returns the current owner user IDs sorted alphabetically. An
// empty slice (never nil) is returned when no owners are configured.
func (s *OwnersStore) List() ([]string, error) {
	var ids []string
	if err := s.client.KV.Get(ownersKey, &ids); err != nil {
		return nil, fmt.Errorf("read attribute owners: %w", err)
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// Contains reports whether userID is currently an owner. Equivalent
// to List followed by membership testing; given as a convenience so
// call sites can express intent more clearly.
func (s *OwnersStore) Contains(userID string) (bool, error) {
	ids, err := s.List()
	if err != nil {
		return false, err
	}
	return slices.Contains(ids, userID), nil
}

// Add inserts userID into the owner set. No-op (returning the
// current list) when the user is already an owner. The mutation runs
// inside a CAS loop so concurrent admin actions on different cluster
// nodes cannot lose updates.
func (s *OwnersStore) Add(userID string) ([]string, error) {
	return s.mutate(func(current []string) ([]string, error) {
		if slices.Contains(current, userID) {
			return current, nil
		}
		return append(current, userID), nil
	})
}

// Remove deletes userID from the owner set. No-op when the user is
// not currently an owner.
func (s *OwnersStore) Remove(userID string) ([]string, error) {
	return s.mutate(func(current []string) ([]string, error) {
		return slices.DeleteFunc(current, func(id string) bool { return id == userID }), nil
	})
}

// mutate is the single CAS-based write primitive. The fn callback is
// passed a defensive copy of the current state and returns the
// desired next state; it may run multiple times if a competing writer
// updated the same key in between our read and write.
func (s *OwnersStore) mutate(fn func([]string) ([]string, error)) ([]string, error) {
	var result []string
	err := s.client.KV.SetAtomicWithRetries(ownersKey, func(oldValue []byte) (any, error) {
		var current []string
		if len(oldValue) > 0 {
			if err := json.Unmarshal(oldValue, &current); err != nil {
				return nil, fmt.Errorf("decode attribute owners: %w", err)
			}
		}
		next, err := fn(slices.Clone(current))
		if err != nil {
			return nil, err
		}
		result = dedupSorted(next)
		return result, nil
	})
	if err != nil {
		return nil, fmt.Errorf("set attribute owners: %w", err)
	}
	return result, nil
}
