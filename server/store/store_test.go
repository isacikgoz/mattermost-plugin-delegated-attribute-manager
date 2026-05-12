// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package store

import (
	"bytes"
	"encoding/json"
	"sync"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/mock"
)

// fakeKV is a minimal in-memory KV that mirrors the subset of
// `plugin.API` the stores depend on. It implements proper CAS
// semantics (KVCompareAndSet) so the store's CAS retry loop can be
// exercised end-to-end and concurrent writers can be safely simulated.
type fakeKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newFakeKV() *fakeKV {
	return &fakeKV{data: make(map[string][]byte)}
}

func (k *fakeKV) get(key string) []byte {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.data[key]; ok {
		out := make([]byte, len(v))
		copy(out, v)
		return out
	}
	return nil
}

// set unconditionally overwrites the value.
func (k *fakeKV) set(key string, value []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.data[key] = append([]byte(nil), value...)
}

// compareAndSet only writes when the current value bytes equal expected.
func (k *fakeKV) compareAndSet(key string, expected, value []byte) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	current := k.data[key]
	if !bytes.Equal(current, expected) {
		return false
	}
	if value == nil {
		delete(k.data, key)
	} else {
		k.data[key] = append([]byte(nil), value...)
	}
	return true
}

// newTestClient wires a `plugintest.API` that delegates KV calls to
// the supplied fakeKV. Returns the built `pluginapi.Client` plus the
// underlying mock (for any non-KV expectations a test wants to add).
func newTestClient(t *testing.T, kv *fakeKV) (*pluginapi.Client, *plugintest.API) {
	t.Helper()
	api := &plugintest.API{}

	api.On("KVGet", mock.AnythingOfType("string")).Return(func(key string) []byte {
		return kv.get(key)
	}, nil)

	api.On("KVSetWithOptions",
		mock.AnythingOfType("string"),
		mock.Anything,
		mock.AnythingOfType("model.PluginKVSetOptions"),
	).Return(func(key string, value []byte, opts model.PluginKVSetOptions) bool {
		if opts.Atomic {
			return kv.compareAndSet(key, opts.OldValue, value)
		}
		kv.set(key, value)
		return true
	}, nil)

	return pluginapi.NewClient(api, nil), api
}

func decodeOwners(t *testing.T, raw []byte) []string {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode owners: %v", err)
	}
	return out
}

func decodeRecords(t *testing.T, raw []byte) []Record {
	t.Helper()
	if len(raw) == 0 {
		return nil
	}
	var out []Record
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode records: %v", err)
	}
	return out
}
