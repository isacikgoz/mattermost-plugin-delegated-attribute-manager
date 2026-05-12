// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
)

// userValuesResponse mirrors the shape mattermost-server's User
// Attributes API returns from `GET /users/{user_id}/custom_profile_attributes`:
// a flat field_id -> raw JSON value map. Schema metadata (name/type/
// options) is fetched separately from the attributes list endpoint and
// joined client-side by field id.
type userValuesResponse map[string]json.RawMessage

// userValuesPatchRequest is the patch body sent by the webapp; same
// shape mattermost-server uses for `PATCH /custom_profile_attributes/values`.
type userValuesPatchRequest map[string]json.RawMessage

// handleGetUserValues returns CPA values for the target user, filtered
// to attributes the caller can manage. Each value is the raw JSON the
// CPA store returned, so the webapp can render single/multi types
// without server-side coercion.
func (a *API) handleGetUserValues(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	targetUserID := mux.Vars(r)["user_id"]

	if !model.IsValidId(targetUserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	target, err := a.plugin.client.User.Get(targetUserID)
	if err != nil || target == nil {
		writeJSONError(w, http.StatusNotFound, "User not found")
		return
	}

	manageable, err := a.plugin.attributesManageableBy(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load accessible attributes")
		return
	}
	if len(manageable) == 0 {
		writeJSON(w, http.StatusOK, userValuesResponse{})
		return
	}

	values, err := a.plugin.client.Property.SearchPropertyValues(a.plugin.cpaGroupID, model.PropertyValueSearchOpts{
		TargetType: model.PropertyValueTargetTypeUser,
		TargetIDs:  []string{targetUserID},
		PerPage:    200,
	})
	if err != nil {
		a.plugin.client.Log.Error("Failed to read CPA values", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute values")
		return
	}

	manageableSet := make(map[string]struct{}, len(manageable))
	for _, m := range manageable {
		manageableSet[m.record.FieldID] = struct{}{}
	}

	out := userValuesResponse{}
	for _, v := range values {
		if v.DeleteAt != 0 {
			continue
		}
		if _, ok := manageableSet[v.FieldID]; !ok {
			continue
		}
		out[v.FieldID] = v.Value
	}

	writeJSON(w, http.StatusOK, out)
}

// handleSetUserValues upserts CPA values for the target user. The
// request body is a field_id -> raw JSON value map, matching the
// mattermost-server CPA values patch endpoint. Each requested field is
// authorized against the caller's manageable set; any disallowed field
// causes the entire request to fail with 403 so partial writes never
// happen. Each value is sanitized and validated against its field's
// declared type via the canonical `model.SanitizeAndValidatePropertyValue`.
func (a *API) handleSetUserValues(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	targetUserID := mux.Vars(r)["user_id"]

	if !model.IsValidId(targetUserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	target, err := a.plugin.client.User.Get(targetUserID)
	if err != nil || target == nil {
		writeJSONError(w, http.StatusNotFound, "User not found")
		return
	}

	var req userValuesPatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if len(req) == 0 {
		writeJSON(w, http.StatusOK, userValuesResponse{})
		return
	}

	manageable, err := a.plugin.attributesManageableBy(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load accessible attributes")
		return
	}
	manageableSet := make(map[string]manageableAttribute, len(manageable))
	for _, m := range manageable {
		manageableSet[m.record.FieldID] = m
	}

	// Authorize first -- any disallowed field aborts the write.
	for fieldID := range req {
		if _, ok := manageableSet[fieldID]; !ok {
			writeJSONError(w, http.StatusForbidden, "You do not have access to one or more requested attributes")
			return
		}
	}

	upserts := make([]*model.PropertyValue, 0, len(req))
	for fieldID, raw := range req {
		if len(raw) == 0 {
			raw = json.RawMessage("null")
		}

		// Validate the value against the field's declared type and
		// (for select/multiselect) its option set.
		field, getErr := a.plugin.client.Property.GetPropertyField(a.plugin.cpaGroupID, fieldID)
		if getErr != nil {
			writeJSONError(w, http.StatusBadRequest, "Unknown attribute")
			return
		}
		cpaField, convErr := model.NewCPAFieldFromPropertyField(field)
		if convErr != nil {
			writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute schema")
			return
		}
		// `null` and empty arrays clear the value; let those through
		// without type validation since they don't carry data.
		if !isNullOrEmpty(raw) {
			sanitized, validateErr := model.SanitizeAndValidatePropertyValue(cpaField, raw)
			if validateErr != nil {
				writeJSONError(w, http.StatusBadRequest, validateErr.Error())
				return
			}
			raw = sanitized
		}

		upserts = append(upserts, &model.PropertyValue{
			TargetID:   targetUserID,
			TargetType: model.PropertyValueTargetTypeUser,
			GroupID:    a.plugin.cpaGroupID,
			FieldID:    fieldID,
			Value:      raw,
		})
	}

	if _, err := a.plugin.client.Property.UpsertPropertyValues(upserts); err != nil {
		a.plugin.client.Log.Error("Failed to upsert CPA values", "error", err.Error(),
			"caller_id", callerID, "target_id", targetUserID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to save attribute values")
		return
	}

	a.handleGetUserValues(w, r)
}

// manageableAttribute pairs the metadata record with the caller's role
// so downstream code does not have to recompute it.
type manageableAttribute struct {
	record attributeRecord
	role   string
}

func (p *Plugin) attributesManageableBy(callerID string) ([]manageableAttribute, error) {
	records, err := p.attributesStore.listAll()
	if err != nil {
		return nil, err
	}
	owners, err := p.ownersStore.list()
	if err != nil {
		return nil, err
	}
	callerIsOwner := contains(owners, callerID)

	out := make([]manageableAttribute, 0, len(records))
	for _, rec := range records {
		role := callerRoleFor(rec, callerID, callerIsOwner)
		if role == "" {
			continue
		}
		out = append(out, manageableAttribute{record: rec, role: role})
	}
	return out, nil
}

// isNullOrEmpty reports whether the raw JSON value represents an empty
// payload that should not be type-validated (null, empty string, empty
// array). The CPA store handles these as "clear value".
func isNullOrEmpty(raw json.RawMessage) bool {
	trimmed := trimJSONWhitespace(raw)
	switch string(trimmed) {
	case "", "null", "\"\"", "[]":
		return true
	}
	return false
}

func trimJSONWhitespace(raw json.RawMessage) json.RawMessage {
	out := make([]byte, 0, len(raw))
	for _, b := range raw {
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		}
		out = append(out, b)
	}
	return out
}
