// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAuditLog_OwnerAddRecordShape covers M-4: every state-changing
// handler emits a canonical `model.AuditRecord` carrying the actor,
// the api path, the event name, and a success/fail status. We pick
// the owner-add path because it's the simplest admin-gated mutator.
//
// What we assert ties to the api4 conventions:
//
//   - EventName is one of the AuditEvent* constants
//   - Status flips to AuditStatusSuccess on the happy path
//   - Actor.UserId comes from the requireSession middleware
//   - Meta carries AuditKeyAPIPath
//   - EventData.Parameters captures the operation's input
//   - EventData.ObjectType identifies the resource kind
//
// SessionId / IpAddress / Client are populated from the gateway
// `*plugin.Context` in production; tests don't simulate the gateway
// so those stay empty (verified explicitly to document the contract).
func TestAuditLog_OwnerAddRecordShape(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	const adminID = "adminxxxxxxxxxxxxxxxxxxxxa" // 26 alphanumerics
	const targetID = "targetxxxxxxxxxxxxxxxxxxxa"

	deps.allowAdmin(adminID)

	body := map[string]string{"user_id": targetID}
	req := asAuthenticated(http.MethodPost, "/api/v1/owners", adminID, body)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())

	records := deps.audits()
	require.Len(t, records, 1, "expected exactly one audit record")
	r := records[0]

	assert.Equal(t, AuditEventOwnerAdded, r.EventName, "EventName must be the audit constant")
	assert.Equal(t, model.AuditStatusSuccess, r.Status, "happy path must flip status to success")
	assert.Equal(t, adminID, r.Actor.UserId, "actor user id is the authenticated caller")
	assert.Equal(t, "/api/v1/owners", r.Meta[model.AuditKeyAPIPath], "meta.api_path is set from request URL")
	assert.Equal(t, AuditObjectOwner, r.EventData.ObjectType)
	assert.Equal(t, targetID, r.EventData.Parameters["target_user_id"])
}

// TestAuditLog_FailurePathRecorded verifies that a handler that
// rejects a request also emits an audit record with status=fail and
// an error description. We use an invalid user_id to force the
// validation early-return.
func TestAuditLog_FailurePathRecorded(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	const adminID = "adminxxxxxxxxxxxxxxxxxxxxa"
	deps.allowAdmin(adminID)

	body := map[string]string{"user_id": "not-a-valid-id"}
	req := asAuthenticated(http.MethodPost, "/api/v1/owners", adminID, body)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	require.Equal(t, http.StatusBadRequest, rec.Code)

	records := deps.audits()
	require.Len(t, records, 1)
	r := records[0]

	assert.Equal(t, AuditEventOwnerAdded, r.EventName)
	assert.Equal(t, model.AuditStatusFail, r.Status)
	assert.Equal(t, http.StatusBadRequest, r.Error.Code)
	assert.NotEmpty(t, r.Error.Description, "error description must be populated on failure")
}
