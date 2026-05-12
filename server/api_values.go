// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"

	"github.com/mattermost/mattermost/server/public/model"
)

// userValueView is one CPA value the caller is allowed to see for a
// target user. Value is passed through as raw JSON so the webapp can
// render it the same way Mattermost does (string for single types,
// array of strings for multi).
type userValueView struct {
	FieldID    string          `json:"field_id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Value      json.RawMessage `json:"value"`
	CallerRole string          `json:"caller_role"`
}

type userValuesResponse struct {
	UserID string          `json:"user_id"`
	Values []userValueView `json:"values"`
}

// userValuesPatchRequest accepts a simple field_id -> raw-json map.
// The webapp sends one entry per field; the value should already be
// JSON-encoded the way the Property API expects (a JSON string for
// single types, a JSON array for multi).
type userValuesPatchRequest struct {
	Values map[string]json.RawMessage `json:"values"`
}

// handleGetUserValues returns the current CPA values for the target
// user, filtered to attributes the caller can manage. Each entry is
// labelled with the caller's role so the webapp can decide whether to
// render the editor as read-only.
func (p *Plugin) handleGetUserValues(w http.ResponseWriter, callerID, targetUserID string) {
	if !model.IsValidId(targetUserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	target, err := p.client.User.Get(targetUserID)
	if err != nil || target == nil {
		writeJSONError(w, http.StatusNotFound, "User not found")
		return
	}

	manageable, err := p.attributesManageableBy(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load accessible attributes")
		return
	}
	if len(manageable) == 0 {
		writeJSON(w, http.StatusOK, userValuesResponse{UserID: targetUserID, Values: []userValueView{}})
		return
	}

	values, err := p.client.Property.SearchPropertyValues(p.cpaGroupID, model.PropertyValueSearchOpts{
		TargetType: "user",
		TargetIDs:  []string{targetUserID},
		PerPage:    200,
	})
	if err != nil {
		p.client.Log.Error("Failed to read CPA values", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute values")
		return
	}

	byField := make(map[string]json.RawMessage, len(values))
	for _, v := range values {
		if v.DeleteAt != 0 {
			continue
		}
		byField[v.FieldID] = v.Value
	}

	out := make([]userValueView, 0, len(manageable))
	for _, m := range manageable {
		view, err := p.buildAttributeView(m.record, m.role)
		if err != nil {
			continue
		}
		raw, ok := byField[m.record.FieldID]
		if !ok {
			raw = json.RawMessage("null")
		}
		out = append(out, userValueView{
			FieldID:    m.record.FieldID,
			Name:       view.Name,
			Type:       view.Type,
			Value:      raw,
			CallerRole: m.role,
		})
	}

	writeJSON(w, http.StatusOK, userValuesResponse{UserID: targetUserID, Values: out})
}

// handleSetUserValues upserts the supplied CPA values for the target
// user. Each requested field is checked against the caller's
// accessible-attribute set; any field the caller cannot manage causes
// the entire request to fail with 403 so partial writes never happen.
func (p *Plugin) handleSetUserValues(w http.ResponseWriter, r *http.Request, callerID, targetUserID string) {
	if !model.IsValidId(targetUserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	target, err := p.client.User.Get(targetUserID)
	if err != nil || target == nil {
		writeJSONError(w, http.StatusNotFound, "User not found")
		return
	}

	var req userValuesPatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if len(req.Values) == 0 {
		writeJSON(w, http.StatusOK, userValuesResponse{UserID: targetUserID, Values: []userValueView{}})
		return
	}

	manageable, err := p.attributesManageableBy(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load accessible attributes")
		return
	}
	manageableSet := make(map[string]manageableAttribute, len(manageable))
	for _, m := range manageable {
		manageableSet[m.record.FieldID] = m
	}

	// Authorization first — any disallowed field aborts the write.
	for fieldID := range req.Values {
		if _, ok := manageableSet[fieldID]; !ok {
			writeJSONError(w, http.StatusForbidden, "You do not have access to one or more requested attributes")
			return
		}
	}

	upserts := make([]*model.PropertyValue, 0, len(req.Values))
	for fieldID, raw := range req.Values {
		if len(raw) == 0 {
			raw = json.RawMessage("null")
		}
		upserts = append(upserts, &model.PropertyValue{
			TargetID:   targetUserID,
			TargetType: "user",
			GroupID:    p.cpaGroupID,
			FieldID:    fieldID,
			Value:      raw,
		})
	}

	if _, err := p.client.Property.UpsertPropertyValues(upserts); err != nil {
		p.client.Log.Error("Failed to upsert CPA values", "error", err.Error(),
			"caller_id", callerID, "target_id", targetUserID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to save attribute values")
		return
	}

	p.handleGetUserValues(w, callerID, targetUserID)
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
