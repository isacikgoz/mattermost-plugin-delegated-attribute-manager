// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// userValuesResponse mirrors the shape mattermost-server's User
// Attributes API returns from
// `GET /users/{user_id}/custom_profile_attributes`: a flat
// field_id -> raw JSON value map. Schema metadata (name/type/options)
// is fetched separately via the attributes list endpoint and joined
// client-side by field id.
type userValuesResponse map[string]json.RawMessage

// userValuesPatchRequest is the patch body sent by the webapp; same
// shape mattermost-server uses for
// `PATCH /custom_profile_attributes/values`.
type userValuesPatchRequest map[string]json.RawMessage

// maxValuesPerSearch caps the number of CPA values we read in a
// single search request. The plugin manages a small set of
// attributes and one user typically has at most a handful of values;
// this is a defensive ceiling, not a tuning knob.
const maxValuesPerSearch = 200

// handleGetUserValues returns CPA values for the target user,
// filtered to attributes the caller can manage. Each value is the
// raw JSON the CPA store returned, so the webapp can render
// single/multi-value types without server-side coercion.
//
// Read-only; not audited.
func (a *API) handleGetUserValues(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	targetUserID := mux.Vars(r)[pathParamUserID]

	if !model.IsValidId(targetUserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	target, err := a.deps.Client().User.Get(targetUserID)
	if err = safeErr(err); err != nil || target == nil {
		writeJSONError(w, http.StatusNotFound, "User not found")
		return
	}

	manageable, err := a.attributesManageableBy(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load accessible attributes")
		return
	}
	if len(manageable) == 0 {
		writeJSON(w, http.StatusOK, userValuesResponse{})
		return
	}

	values, err := a.deps.Client().Property.SearchPropertyValues(a.deps.CPAGroupID(), model.PropertyValueSearchOpts{
		TargetType: model.PropertyValueTargetTypeUser,
		TargetIDs:  []string{targetUserID},
		PerPage:    maxValuesPerSearch,
	})
	if err = safeErr(err); err != nil {
		a.deps.Client().Log.Error("Failed to read CPA values", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute values")
		return
	}

	manageableIDs := make(map[string]struct{}, len(manageable))
	for _, rec := range manageable {
		manageableIDs[rec.FieldID] = struct{}{}
	}

	out := userValuesResponse{}
	for _, v := range values {
		if v.DeleteAt != 0 {
			continue
		}
		if _, ok := manageableIDs[v.FieldID]; !ok {
			continue
		}
		out[v.FieldID] = v.Value
	}

	writeJSON(w, http.StatusOK, out)
}

// handleSetUserValues upserts CPA values for the target user. The
// request body is a field_id -> raw JSON value map matching the
// mattermost-server CPA values patch endpoint. Authorization rule:
// every requested field id must be in the caller's manageable set;
// one disallowed entry aborts the entire write so partial updates
// never happen.
//
// Each value is sanitized and validated against its declared type
// via the canonical model.SanitizeAndValidatePropertyValue. We audit
// one event per write, naming all fields touched.
func (a *API) handleSetUserValues(w http.ResponseWriter, r *http.Request) {
	auditRec := a.audit.MakeRecord(r, AuditEventValueWritten)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectValue)

	callerID := callerIDFromContext(r.Context())
	targetUserID := mux.Vars(r)[pathParamUserID]
	model.AddEventParameterToAuditRec(auditRec, "target_user_id", targetUserID)

	if !model.IsValidId(targetUserID) {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid user_id", errInvalidUserID)
		return
	}
	target, err := a.deps.Client().User.Get(targetUserID)
	if err = safeErr(err); err != nil || target == nil {
		rejectClient(w, auditRec, http.StatusNotFound, "User not found", errUserDoesNotExist)
		return
	}

	var req userValuesPatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	if len(req) == 0 {
		auditRec.Success()
		writeJSON(w, http.StatusOK, userValuesResponse{})
		return
	}

	manageable, err := a.attributesManageableBy(callerID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to load accessible attributes", err)
		return
	}
	manageableIDs := make(map[string]struct{}, len(manageable))
	for _, rec := range manageable {
		manageableIDs[rec.FieldID] = struct{}{}
	}

	for fieldID := range req {
		if _, ok := manageableIDs[fieldID]; !ok {
			rejectClient(w, auditRec, http.StatusForbidden,
				"You do not have access to one or more requested attributes", errCallerNotOwner)
			return
		}
	}

	upserts := make([]*model.PropertyValue, 0, len(req))
	touchedFieldIDs := make([]string, 0, len(req))
	for fieldID, raw := range req {
		if len(raw) == 0 {
			raw = json.RawMessage("null")
		}

		field, err := a.deps.Client().Property.GetPropertyField(a.deps.CPAGroupID(), fieldID)
		if err = safeErr(err); err != nil {
			rejectClient(w, auditRec, http.StatusBadRequest, "Unknown attribute", err)
			return
		}
		cpaField, err := model.NewCPAFieldFromPropertyField(field)
		if err != nil {
			a.serverError(w, auditRec, "Failed to load attribute schema", err)
			return
		}

		// `null` and empty arrays/strings clear the value; the CPA
		// validator rejects empty payloads for typed fields, so we
		// short-circuit them here.
		if !isClearValue(raw) {
			sanitized, validateErr := model.SanitizeAndValidatePropertyValue(cpaField, raw)
			if validateErr != nil {
				rejectClient(w, auditRec, http.StatusBadRequest, "Invalid value for attribute", validateErr)
				return
			}
			raw = sanitized
		}

		upserts = append(upserts, &model.PropertyValue{
			TargetID:   targetUserID,
			TargetType: model.PropertyValueTargetTypeUser,
			GroupID:    a.deps.CPAGroupID(),
			FieldID:    fieldID,
			Value:      raw,
		})
		touchedFieldIDs = append(touchedFieldIDs, fieldID)
	}
	model.AddEventParameterToAuditRec(auditRec, "field_ids", touchedFieldIDs)

	_, err = a.deps.Client().Property.UpsertPropertyValues(upserts)
	if err = safeErr(err); err != nil {
		a.serverError(w, auditRec, "Failed to save attribute values", err,
			"caller_id", callerID, "target_user_id", targetUserID)
		return
	}
	auditRec.Success()

	a.handleGetUserValues(w, r)
}

// attributesManageableBy returns every store.Record the caller can
// manage (as owner or delegate). The role is intentionally not
// returned -- callers that only need authorization just check
// membership in the result set.
func (a *API) attributesManageableBy(callerID string) ([]store.Record, error) {
	records, err := a.deps.AttributesStore().ListAll()
	if err != nil {
		return nil, err
	}
	callerIsOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		return nil, err
	}

	out := make([]store.Record, 0, len(records))
	for _, rec := range records {
		if roleFor(rec, callerID, callerIsOwner) != RoleNone {
			out = append(out, rec)
		}
	}
	return out, nil
}

// jsonWhitespace is the set of bytes JSON treats as insignificant
// whitespace.
var jsonWhitespace = []byte(" \t\n\r")

// isClearValue reports whether the raw JSON value represents an
// empty payload that should be treated as "clear value" rather than
// type-validated. The CPA store accepts these without complaint.
func isClearValue(raw json.RawMessage) bool {
	switch string(bytes.Trim(raw, string(jsonWhitespace))) {
	case "", "null", `""`, "[]":
		return true
	}
	return false
}
