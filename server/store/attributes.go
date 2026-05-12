// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/mattermost/mattermost/server/public/pluginapi"
)

// ErrAttributeUnknown is returned by mutations that target a field
// id no record exists for. Callers can match it via errors.Is to
// distinguish "the plugin doesn't manage this attribute" from
// transport / encoding failures.
var ErrAttributeUnknown = errors.New("attribute not managed by the plugin")

// attributesKey is the KV key under which all attribute records are
// persisted. We keep them in a single value (rather than one key per
// attribute) so an authorization decision -- "what attributes is this
// caller allowed to manage?" -- can be answered by a single KV read.
const attributesKey = "attributes"

// Record is the plugin-owned metadata about a Custom Profile Attribute
// field. The actual schema (name, type, options, ...) lives in
// Mattermost's CPA store; this struct only captures *who* may manage
// that field through this plugin.
type Record struct {
	// FieldID is the Mattermost-generated PropertyField ID.
	FieldID string `json:"field_id"`

	// OwnerUserID is the attribute owner who created this field. Only
	// they (while still in the global owners list) can rename, change
	// options, change access mode, or delete the field through the
	// plugin's APIs.
	OwnerUserID string `json:"owner_user_id"`

	// Delegates is the (deduplicated, sorted) set of user IDs the
	// owner has granted assignment-only rights to. Delegates do NOT
	// need to be in the global attribute owners list.
	Delegates []string `json:"delegates"`
}

// AttributesStore persists the plugin-owned metadata for every CPA
// field this plugin manages.
type AttributesStore struct {
	client *pluginapi.Client
}

func NewAttributesStore(client *pluginapi.Client) *AttributesStore {
	return &AttributesStore{client: client}
}

// ListAll returns every attribute record sorted by field ID for
// stable iteration. Returns an empty slice (never nil) when no
// records exist.
func (s *AttributesStore) ListAll() ([]Record, error) {
	return s.read()
}

// Get returns the record for fieldID along with a boolean indicating
// whether one exists. Callers should treat a missing record as "the
// plugin does not manage this field".
func (s *AttributesStore) Get(fieldID string) (Record, bool, error) {
	records, err := s.read()
	if err != nil {
		return Record{}, false, err
	}
	for _, r := range records {
		if r.FieldID == fieldID {
			return r, true, nil
		}
	}
	return Record{}, false, nil
}

// HasAnyDelegation reports whether userID is a delegate on at least
// one attribute. Used by the webapp to decide whether to expose the
// product-switcher entry to non-owners.
func (s *AttributesStore) HasAnyDelegation(userID string) (bool, error) {
	records, err := s.read()
	if err != nil {
		return false, err
	}
	for _, r := range records {
		if slices.Contains(r.Delegates, userID) {
			return true, nil
		}
	}
	return false, nil
}

// Mutate is the CAS-based write primitive. The fn callback receives a
// defensive copy of the current record set and must return the
// desired next state. It may be invoked more than once if a competing
// writer updated the same key between our read and write.
//
// Use Mutate (not the convenience helpers below) when the mutation
// must be conditioned on freshly-read state from another KV key --
// e.g., re-checking owner membership during a create. The fn callback
// is the authoritative TOCTOU boundary for the write.
func (s *AttributesStore) Mutate(fn func([]Record) ([]Record, error)) ([]Record, error) {
	var result []Record
	err := s.client.KV.SetAtomicWithRetries(attributesKey, func(oldValue []byte) (any, error) {
		var current []Record
		if len(oldValue) > 0 {
			if err := json.Unmarshal(oldValue, &current); err != nil {
				return nil, fmt.Errorf("decode attribute records: %w", err)
			}
		}
		next, err := fn(cloneRecords(current))
		if err != nil {
			return nil, err
		}
		// Canonicalize on every write so on-disk form is stable.
		for i := range next {
			next[i].Delegates = dedupSorted(next[i].Delegates)
		}
		slices.SortFunc(next, func(a, b Record) int {
			return cmp.Compare(a.FieldID, b.FieldID)
		})
		result = next
		return next, nil
	})
	if err != nil {
		return nil, fmt.Errorf("set attribute records: %w", err)
	}
	return result, nil
}

// Add inserts rec. The validate callback runs *inside* the CAS loop
// on every retry, after the latest record-set is read but before the
// write is attempted -- this is the right place to assert "the
// caller is still an attribute owner" so a mid-flight admin demotion
// cannot produce an orphaned record. validate may be nil for
// unconditional inserts.
func (s *AttributesStore) Add(rec Record, validate func() error) error {
	_, err := s.Mutate(func(records []Record) ([]Record, error) {
		if validate != nil {
			if err := validate(); err != nil {
				return nil, err
			}
		}
		if slices.ContainsFunc(records, func(r Record) bool { return r.FieldID == rec.FieldID }) {
			return nil, fmt.Errorf("attribute %q already exists", rec.FieldID)
		}
		return append(records, rec), nil
	})
	return err
}

// Remove deletes the record for fieldID. No-op when no record exists.
func (s *AttributesStore) Remove(fieldID string) error {
	_, err := s.Mutate(func(records []Record) ([]Record, error) {
		return slices.DeleteFunc(records, func(r Record) bool {
			return r.FieldID == fieldID
		}), nil
	})
	return err
}

// AddDelegate adds userID to the delegate list of fieldID. The
// validate callback runs inside CAS so the owner-status check stays
// authoritative right up to the write. Returns the resulting record
// (post-mutation) for convenience.
//
// Returns ErrAttributeUnknown wrapped, when the field id is not in
// the store.
func (s *AttributesStore) AddDelegate(fieldID, userID string, validate func() error) (Record, error) {
	var updated Record
	_, err := s.Mutate(func(records []Record) ([]Record, error) {
		if validate != nil {
			if err := validate(); err != nil {
				return nil, err
			}
		}
		idx := indexOf(records, fieldID)
		if idx < 0 {
			return nil, fmt.Errorf("%w: %s", ErrAttributeUnknown, fieldID)
		}
		rec := records[idx]
		if !slices.Contains(rec.Delegates, userID) {
			rec.Delegates = append(rec.Delegates, userID)
			records[idx] = rec
		}
		updated = rec
		return records, nil
	})
	if err != nil {
		return Record{}, err
	}
	return updated, nil
}

// RemoveDelegate strips userID from the delegate list of fieldID.
// Returns ErrAttributeUnknown wrapped, when the field id is not in
// the store.
func (s *AttributesStore) RemoveDelegate(fieldID, userID string) (Record, error) {
	var updated Record
	_, err := s.Mutate(func(records []Record) ([]Record, error) {
		idx := indexOf(records, fieldID)
		if idx < 0 {
			return nil, fmt.Errorf("%w: %s", ErrAttributeUnknown, fieldID)
		}
		rec := records[idx]
		rec.Delegates = slices.DeleteFunc(rec.Delegates, func(d string) bool {
			return d == userID
		})
		records[idx] = rec
		updated = rec
		return records, nil
	})
	if err != nil {
		return Record{}, err
	}
	return updated, nil
}

func (s *AttributesStore) read() ([]Record, error) {
	var records []Record
	if err := s.client.KV.Get(attributesKey, &records); err != nil {
		return nil, fmt.Errorf("read attribute records: %w", err)
	}
	if records == nil {
		return []Record{}, nil
	}
	slices.SortFunc(records, func(a, b Record) int {
		return cmp.Compare(a.FieldID, b.FieldID)
	})
	return records, nil
}

// cloneRecords returns a deep copy of in (the Delegates slice is
// also cloned) so callers can mutate the returned slice without
// disturbing the source.
func cloneRecords(in []Record) []Record {
	out := slices.Clone(in)
	for i := range out {
		out[i].Delegates = slices.Clone(in[i].Delegates)
	}
	return out
}

// indexOf returns the index of the first record whose FieldID
// matches, or -1 if none.
func indexOf(records []Record, fieldID string) int {
	return slices.IndexFunc(records, func(r Record) bool {
		return r.FieldID == fieldID
	})
}
