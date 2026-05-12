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

// kvKeyAttributes is the KV-store key holding metadata for every CPA
// field this plugin manages. Persisting the full list under one key lets
// us treat reads and writes atomically (via plugin KV CAS semantics) at
// the cost of an O(n) scan; n is expected to stay small.
const kvKeyAttributes = "attributes"

// attributeRecord describes the plugin-owned metadata sitting alongside
// each Custom Profile Attribute field. The actual field schema (name,
// type, options, ...) lives in Mattermost's CPA store; this struct only
// captures *who* may manage that field through the plugin.
type attributeRecord struct {
	// FieldID is the Mattermost-generated PropertyField ID.
	FieldID string `json:"field_id"`

	// OwnerUserID is the attribute owner who created this field. Only
	// they (while still in the global owners list) can rename, change
	// options, change access mode, or delete the field through the
	// plugin's APIs.
	OwnerUserID string `json:"owner_user_id"`

	// Delegates is the (deduplicated, sorted) set of user IDs the owner
	// has granted assignment-only rights to. Delegates do NOT need to be
	// in the global attribute owners list.
	Delegates []string `json:"delegates"`
}

// attributesStore is a thin KV-store wrapper for attributeRecord values.
type attributesStore struct {
	client *pluginapi.Client
	mu     sync.Mutex
}

func newAttributesStore(client *pluginapi.Client) *attributesStore {
	return &attributesStore{client: client}
}

// listAll returns every attribute record sorted by field ID for stable
// output. The returned slice is safe to mutate; it is decoded from KV
// each call.
func (s *attributesStore) listAll() ([]attributeRecord, error) {
	var records []attributeRecord
	if err := s.client.KV.Get(kvKeyAttributes, &records); err != nil {
		return nil, errors.Wrap(err, "failed to read attribute metadata from KV store")
	}
	if records == nil {
		records = []attributeRecord{}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].FieldID < records[j].FieldID })
	return records, nil
}

// get returns the record for fieldID along with a boolean indicating
// whether one exists. Callers should treat a missing record as "the
// plugin does not manage this field".
func (s *attributesStore) get(fieldID string) (attributeRecord, bool, error) {
	records, err := s.listAll()
	if err != nil {
		return attributeRecord{}, false, err
	}
	for _, r := range records {
		if r.FieldID == fieldID {
			return r, true, nil
		}
	}
	return attributeRecord{}, false, nil
}

// upsert replaces (or inserts) the record for rec.FieldID and persists
// the full slice. Always called under s.mu so concurrent webapp requests
// from the same node do not race; cluster-wide consistency relies on
// plugin KV.Set's CAS retries.
func (s *attributesStore) upsert(rec attributeRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	records, err := s.listAll()
	if err != nil {
		return err
	}

	rec.Delegates = dedupSortedStrings(rec.Delegates)

	replaced := false
	for i, r := range records {
		if r.FieldID == rec.FieldID {
			records[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		records = append(records, rec)
	}

	return s.persist(records)
}

// remove deletes the record for fieldID. It is a no-op when no record
// exists for fieldID, so callers can run it after deleting the
// underlying CPA field without checking existence first.
func (s *attributesStore) remove(fieldID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	records, err := s.listAll()
	if err != nil {
		return err
	}
	out := records[:0]
	for _, r := range records {
		if r.FieldID == fieldID {
			continue
		}
		out = append(out, r)
	}
	return s.persist(out)
}

// addDelegate inserts userID into the field's delegate list and returns
// the updated record. The caller is expected to have already authorized
// the operation.
func (s *attributesStore) addDelegate(fieldID, userID string) (attributeRecord, error) {
	rec, ok, err := s.get(fieldID)
	if err != nil {
		return attributeRecord{}, err
	}
	if !ok {
		return attributeRecord{}, errors.Errorf("attribute %q is not managed by the plugin", fieldID)
	}
	for _, id := range rec.Delegates {
		if id == userID {
			return rec, nil
		}
	}
	rec.Delegates = dedupSortedStrings(append(rec.Delegates, userID))
	if err := s.upsert(rec); err != nil {
		return attributeRecord{}, err
	}
	return rec, nil
}

// removeDelegate removes userID from the field's delegate list and
// returns the updated record. No-op when the user was not delegated.
func (s *attributesStore) removeDelegate(fieldID, userID string) (attributeRecord, error) {
	rec, ok, err := s.get(fieldID)
	if err != nil {
		return attributeRecord{}, err
	}
	if !ok {
		return attributeRecord{}, errors.Errorf("attribute %q is not managed by the plugin", fieldID)
	}
	filtered := make([]string, 0, len(rec.Delegates))
	for _, id := range rec.Delegates {
		if id != userID {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) == len(rec.Delegates) {
		return rec, nil
	}
	rec.Delegates = filtered
	if err := s.upsert(rec); err != nil {
		return attributeRecord{}, err
	}
	return rec, nil
}

// hasAnyDelegation reports whether userID is listed as a delegate on at
// least one attribute. The webapp uses this to decide whether to show
// the product-switcher entry to a non-owner.
func (s *attributesStore) hasAnyDelegation(userID string) (bool, error) {
	records, err := s.listAll()
	if err != nil {
		return false, err
	}
	for _, r := range records {
		for _, id := range r.Delegates {
			if id == userID {
				return true, nil
			}
		}
	}
	return false, nil
}

// removeUserEverywhere strips userID out of every delegate list and
// returns the field IDs that changed. Useful when an account is
// deleted or to keep ownership transitions tidy.
func (s *attributesStore) removeUserEverywhere(userID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	records, err := s.listAll()
	if err != nil {
		return nil, err
	}

	changed := []string{}
	for i, r := range records {
		filtered := make([]string, 0, len(r.Delegates))
		for _, id := range r.Delegates {
			if id != userID {
				filtered = append(filtered, id)
			}
		}
		if len(filtered) != len(r.Delegates) {
			records[i].Delegates = filtered
			changed = append(changed, r.FieldID)
		}
	}

	if len(changed) == 0 {
		return changed, nil
	}
	if err := s.persist(records); err != nil {
		return nil, err
	}
	return changed, nil
}

func (s *attributesStore) persist(records []attributeRecord) error {
	value, err := json.Marshal(records)
	if err != nil {
		return errors.Wrap(err, "failed to marshal attribute metadata")
	}
	if _, err := s.client.KV.Set(kvKeyAttributes, value); err != nil {
		return errors.Wrap(err, "failed to persist attribute metadata")
	}
	return nil
}
