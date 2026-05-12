// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
)

// kvKeyAttributeOwners is the KV-store key under which the list of attribute
// owner user IDs is persisted. Storing them as a single key keeps reads cheap
// and lets us rely on the plugin KV-store atomic-CAS semantics for writes.
const kvKeyAttributeOwners = "attribute_owners"

// ownersStore is a thin wrapper around the plugin KV-store that handles
// concurrency-safe reads and writes for the attribute owner set.
type ownersStore struct {
	client *pluginapi.Client
	mu     sync.Mutex
}

func newOwnersStore(client *pluginapi.Client) *ownersStore {
	return &ownersStore{client: client}
}

// list returns the persisted owner user IDs sorted alphabetically. An empty
// slice (never nil) is returned when no owners are configured.
func (s *ownersStore) list() ([]string, error) {
	var ids []string
	if err := s.client.KV.Get(kvKeyAttributeOwners, &ids); err != nil {
		return nil, errors.Wrap(err, "failed to read attribute owners from KV store")
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// set replaces the persisted owner list with the given IDs (deduplicated and
// sorted) using a CAS write so concurrent writes from multiple cluster nodes
// retry instead of clobbering each other.
func (s *ownersStore) set(ids []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cleaned := dedupSortedStrings(ids)
	value, err := json.Marshal(cleaned)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal attribute owners")
	}
	if _, err := s.client.KV.Set(kvKeyAttributeOwners, value); err != nil {
		return nil, errors.Wrap(err, "failed to persist attribute owners")
	}
	return cleaned, nil
}

// add inserts userID into the owner set if missing and returns the resulting
// list. It is a no-op (returning the existing list) when the user is already
// an owner.
func (s *ownersStore) add(userID string) ([]string, error) {
	current, err := s.list()
	if err != nil {
		return nil, err
	}
	for _, id := range current {
		if id == userID {
			return current, nil
		}
	}
	return s.set(append(current, userID))
}

// remove deletes userID from the owner set if present and returns the
// resulting list. It is a no-op when the user is not currently an owner.
func (s *ownersStore) remove(userID string) ([]string, error) {
	current, err := s.list()
	if err != nil {
		return nil, err
	}
	filtered := make([]string, 0, len(current))
	for _, id := range current {
		if id != userID {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) == len(current) {
		return current, nil
	}
	return s.set(filtered)
}

func dedupSortedStrings(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
