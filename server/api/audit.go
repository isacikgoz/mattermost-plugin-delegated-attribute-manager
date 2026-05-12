// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// Audit event names. Stable strings (no version suffix) so SIEM
// rules and log queries can pin to them across handler refactors.
// Naming convention: `<noun>_<verb>` to mirror the api4 convention
// (`model.AuditEventCreateAccessControlPolicy`, etc.).
const (
	AuditEventOwnerAdded      = "delegated_attributes_owner_added"
	AuditEventOwnerRemoved    = "delegated_attributes_owner_removed"
	AuditEventAttrCreated     = "delegated_attributes_attribute_created"
	AuditEventAttrUpdated     = "delegated_attributes_attribute_updated"
	AuditEventAttrDeleted     = "delegated_attributes_attribute_deleted"
	AuditEventDelegateAdded   = "delegated_attributes_delegate_added"
	AuditEventDelegateRemoved = "delegated_attributes_delegate_removed"
	AuditEventValueWritten    = "delegated_attributes_value_written"
)

// Object types we attach to records via `rec.AddEventObjectType` so
// audit consumers can filter by the kind of resource that changed.
const (
	AuditObjectAttribute = "cpa_field"
	AuditObjectOwner     = "attribute_owner"
	AuditObjectDelegate  = "attribute_delegate"
	AuditObjectValue     = "attribute_value"
)

// Auditor builds and emits canonical `model.AuditRecord` values for
// every state-changing handler. The intended pattern mirrors
// mattermost-server's api4 handlers:
//
//	auditRec := a.audit.MakeRecord(r, AuditEventAttrCreated)
//	defer a.audit.LogRecord(auditRec)
//	model.AddEventParameterAuditableToAuditRec(auditRec, "field", &cpaField)
//	// ... do the work ...
//	auditRec.Success()
//	auditRec.AddEventObjectType(AuditObjectAttribute)
//	auditRec.AddEventResultState(created)
//
// The status starts as `Fail`, so a handler that returns early
// (validation error, permission denied, etc.) automatically logs the
// failure. Handlers must call `Success()` on the happy path.
type Auditor struct {
	sink func(*model.AuditRecord)
}

// NewAuditor wires the audit sink. In production `sink` is
// `Plugin.LogAuditRec` (which forwards to `p.API.LogAuditRec`); in
// tests it is a slice-collector so assertions can inspect emitted
// records.
func NewAuditor(sink func(*model.AuditRecord)) *Auditor {
	return &Auditor{sink: sink}
}

// MakeRecord starts a new audit record for the given event. The
// returned record is pre-populated with:
//
//   - EventName, Status (= Fail until rec.Success())
//   - Actor.UserId        from the requireSession middleware
//   - Actor.SessionId     from the gateway-supplied plugin.Context
//   - Actor.Client        from plugin.Context.UserAgent
//   - Actor.IpAddress     from plugin.Context.IPAddress
//   - Meta[api_path]      from the request URL
//
// Tests that call handlers without going through Plugin.ServeHTTP
// will see Actor.{SessionId,Client,IpAddress} empty -- the only
// always-populated field is Actor.UserId.
func (a *Auditor) MakeRecord(r *http.Request, event string) *model.AuditRecord {
	rec := plugin.MakeAuditRecord(event, model.AuditStatusFail)
	rec.Actor.UserId = callerIDFromContext(r.Context())
	if pc, ok := pluginContextFromContext(r.Context()); ok {
		rec.Actor.SessionId = pc.SessionId
		rec.Actor.Client = pc.UserAgent
		rec.Actor.IpAddress = pc.IPAddress
	}
	rec.AddMeta(model.AuditKeyAPIPath, r.URL.Path)
	return rec
}

// LogRecord emits the record to the configured sink. Safe to call
// with nil (no-op) so handlers can `defer auditor.LogRecord(rec)`
// without first checking that creation succeeded.
func (a *Auditor) LogRecord(rec *model.AuditRecord) {
	if rec == nil || a.sink == nil {
		return
	}
	a.sink(rec)
}

// failAudit stamps the record's error fields from a Go error.
// Convenience for the response helpers (rejectClient, serverError);
// handlers should not call this directly.
func failAudit(rec *model.AuditRecord, statusCode int, err error) {
	if rec == nil {
		return
	}
	rec.Status = model.AuditStatusFail
	rec.AddErrorCode(statusCode)
	if err != nil {
		rec.AddErrorDesc(err.Error())
	}
}
