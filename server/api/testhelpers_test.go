// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin/plugintest"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/stretchr/testify/mock"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// loggingAPI embeds plugintest.API but overrides the variadic
// logging methods so tests don't have to declare positional
// `mock.Anything` expectations for every possible kv-pair count.
// Captured calls are stored on `entries` so tests can assert on
// audit-log emission.
type loggingAPI struct {
	*plugintest.API
	mu      sync.Mutex
	entries []logEntry
}

type logEntry struct {
	level string
	msg   string
	kv    []any
}

func (l *loggingAPI) record(level, msg string, kv []any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, logEntry{level: level, msg: msg, kv: append([]any(nil), kv...)})
}

func (l *loggingAPI) LogInfo(msg string, kv ...any)  { l.record("info", msg, kv) }
func (l *loggingAPI) LogWarn(msg string, kv ...any)  { l.record("warn", msg, kv) }
func (l *loggingAPI) LogDebug(msg string, kv ...any) { l.record("debug", msg, kv) }
func (l *loggingAPI) LogError(msg string, kv ...any) { l.record("error", msg, kv) }

// snapshot returns a copy of all captured log entries to date.
func (l *loggingAPI) snapshot() []logEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]logEntry, len(l.entries))
	copy(out, l.entries)
	return out
}

// fakeKV is a minimal in-memory KV used by the fake plugintest.API
// wired into the api package tests. Unlike the store/store_test.go
// version (which lives in another package), this one mirrors the
// same minimal contract: KVGet returns the current bytes; KVSet with
// `Atomic` opts performs CAS.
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
		return append([]byte(nil), v...)
	}
	return nil
}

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

func (k *fakeKV) set(key string, value []byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.data[key] = append([]byte(nil), value...)
}

// fakeDeps is a programmable api.Deps for tests. The wrapped
// plugintest.API can be augmented with additional .On expectations
// per test via fakeDeps.api. The `logs` accessor surfaces every log
// call the handler chain made; `auditRecords` collects every audit
// record emitted via `Deps.LogAuditRec` so M-4 assertions can
// inspect the canonical model.AuditRecord shape.
type fakeDeps struct {
	api          *plugintest.API
	logs         *loggingAPI
	client       *pluginapi.Client
	kv           *fakeKV
	owners       *store.OwnersStore
	attrs        *store.AttributesStore
	pluginID     string
	cpaGroupID   string
	wsAccess     []string
	wsAttributes [][]string
	wsMu         sync.Mutex

	auditMu      sync.Mutex
	auditRecords []*model.AuditRecord
}

func (d *fakeDeps) Client() *pluginapi.Client               { return d.client }
func (d *fakeDeps) PluginID() string                        { return d.pluginID }
func (d *fakeDeps) CPAGroupID() string                      { return d.cpaGroupID }
func (d *fakeDeps) OwnersStore() *store.OwnersStore         { return d.owners }
func (d *fakeDeps) AttributesStore() *store.AttributesStore { return d.attrs }

func (d *fakeDeps) PublishAccessChanged(userID string) {
	d.wsMu.Lock()
	defer d.wsMu.Unlock()
	d.wsAccess = append(d.wsAccess, userID)
}

func (d *fakeDeps) PublishAttributesChanged(userIDs ...string) {
	d.wsMu.Lock()
	defer d.wsMu.Unlock()
	d.wsAttributes = append(d.wsAttributes, append([]string(nil), userIDs...))
}

// LogAuditRec collects emitted records on `auditRecords` so tests
// can assert against the canonical `model.AuditRecord` shape rather
// than parsing log output.
func (d *fakeDeps) LogAuditRec(rec *model.AuditRecord) {
	d.auditMu.Lock()
	defer d.auditMu.Unlock()
	if rec != nil {
		clone := *rec
		d.auditRecords = append(d.auditRecords, &clone)
	}
}

// audits returns a snapshot of the captured audit records.
func (d *fakeDeps) audits() []*model.AuditRecord {
	d.auditMu.Lock()
	defer d.auditMu.Unlock()
	out := make([]*model.AuditRecord, len(d.auditRecords))
	copy(out, d.auditRecords)
	return out
}

// newFakeDeps constructs a Deps backed by an in-memory KV. The
// returned `api` field is the underlying plugintest.API mock so
// tests can layer additional `.On()` expectations for non-KV calls.
func newFakeDeps(t *testing.T) *fakeDeps {
	t.Helper()
	mockAPI := &plugintest.API{}
	logs := &loggingAPI{API: mockAPI}
	kv := newFakeKV()

	mockAPI.On("KVGet", mock.AnythingOfType("string")).Return(func(key string) []byte {
		return kv.get(key)
	}, nil)

	mockAPI.On("KVSetWithOptions",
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

	// Default permissive user lookup -- echoes the requested id back
	// as a synthetic active user. Tests that need specific user
	// fields can override this with a more specific .On() call (the
	// first match wins in testify mock).
	mockAPI.On("GetUser", mock.AnythingOfType("string")).Return(
		func(id string) *model.User {
			return &model.User{
				Id:       id,
				Username: "u-" + id,
				Email:    "u@example.test",
			}
		},
		(*model.AppError)(nil),
	).Maybe()

	client := pluginapi.NewClient(logs, nil)

	return &fakeDeps{
		api:        mockAPI,
		logs:       logs,
		client:     client,
		kv:         kv,
		owners:     store.NewOwnersStore(client),
		attrs:      store.NewAttributesStore(client),
		pluginID:   "com.mattermost.delegated-attribute-manager",
		cpaGroupID: "test-group-id",
	}
}

// allowAdmin marks callerID as a system admin for any subsequent
// HasPermissionTo check on the wrapped API. Use it on tests that
// hit the owner-management endpoints (which are admin-gated).
func (d *fakeDeps) allowAdmin(callerID string) {
	d.api.On("HasPermissionTo", callerID, mock.Anything).Return(true)
}

// asAuthenticated returns a request whose context already carries
// the `Mattermost-User-Id` header. Convenience for tests that bypass
// the requireSession middleware.
func asAuthenticated(method, target, callerID string, body any) *http.Request {
	var bodyReader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyReader = bytes.NewReader(raw)
	}
	var req *http.Request
	if bodyReader == nil {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, bodyReader)
	}
	req.Header.Set("Mattermost-User-Id", callerID)
	req.Header.Set("Content-Type", "application/json")
	return req
}
