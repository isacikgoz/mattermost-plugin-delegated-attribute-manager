// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/pkg/errors"
)

// attributeResponse embeds the canonical model.CPAField sent to the
// webapp so the schema portion stays byte-identical to mattermost-server's
// User Attributes API. The plugin-specific delegation envelope sits
// alongside it: who created the attribute, who can assign its values,
// and the caller's role on this particular attribute.
type attributeResponse struct {
	*model.CPAField
	Owner      *userBrief  `json:"owner"`
	Delegates  []userBrief `json:"delegates"`
	CallerRole string      `json:"caller_role"`
}

type listAttributesResponse struct {
	Attributes []attributeResponse `json:"attributes"`
}

// addDelegateRequest is the only plugin-specific request body the
// attribute API exposes; everything else takes canonical model types.
type addDelegateRequest struct {
	UserID string `json:"user_id"`
}

type delegatesResponse struct {
	Delegates []userBrief `json:"delegates"`
}

// userBrief is the trimmed user shape returned to the webapp for owner
// and delegate listings. We keep it plugin-local because the public
// model.User exposes far more than the webapp needs here.
type userBrief struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	Email     string `json:"email,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
}

// handleListAttributes returns every attribute the caller can manage,
// each annotated with the caller's role ("owner" or "delegate").
// System admins get the same view as if they were a regular caller --
// they only see attributes for which they are explicitly listed as
// owner or delegate, which keeps the workspace honest about the
// delegated-management contract. Admins still have unrestricted access
// through System Console > User Attributes for any non-protected fields.
func (a *API) handleListAttributes(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	records, err := a.plugin.attributesStore.listAll()
	if err != nil {
		a.plugin.client.Log.Error("Failed to list attributes", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}

	owners, err := a.plugin.ownersStore.list()
	if err != nil {
		a.plugin.client.Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}
	callerIsOwner := contains(owners, callerID)

	out := make([]attributeResponse, 0, len(records))
	for _, rec := range records {
		role := callerRoleFor(rec, callerID, callerIsOwner)
		if role == "" {
			continue
		}
		response, viewErr := a.plugin.buildAttributeResponse(rec, role)
		if viewErr != nil {
			a.plugin.client.Log.Warn("Skipping attribute we cannot hydrate",
				"field_id", rec.FieldID, "error", viewErr.Error())
			continue
		}
		out = append(out, response)
	}

	writeJSON(w, http.StatusOK, listAttributesResponse{Attributes: out})
}

// handleCreateAttribute accepts a model.CPAField payload and creates
// the field with plugin attribution. The `protected` attr is forced
// true so System Console > User Attributes cannot mutate fields the
// plugin manages, and `source_plugin_id` is set so operators
// inspecting the CPA store can identify the field's origin.
func (a *API) handleCreateAttribute(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	owners, err := a.plugin.ownersStore.list()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	if !contains(owners, callerID) {
		writeJSONError(w, http.StatusForbidden, "Only attribute owners can create attributes")
		return
	}

	var cpaField model.CPAField
	if err := json.NewDecoder(r.Body).Decode(&cpaField); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	cpaField.Name = strings.TrimSpace(cpaField.Name)
	cpaField.GroupID = a.plugin.cpaGroupID
	cpaField.Attrs.Protected = true
	cpaField.Attrs.SourcePluginID = manifest.Id
	if cpaField.Attrs.Visibility == "" {
		cpaField.Attrs.Visibility = model.CustomProfileAttributesVisibilityAlways
	}

	if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
		writeJSONError(w, http.StatusBadRequest, appErr.Message)
		return
	}

	pf, err := toRPCSafePropertyField(&cpaField)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to encode attribute")
		return
	}
	if err := model.ValidatePropertyFieldAccessMode(pf); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	created, err := a.plugin.client.Property.CreatePropertyField(pf)
	if err != nil {
		a.plugin.client.Log.Error("Failed to create CPA field", "error", err.Error(), "name", cpaField.Name)
		writeJSONError(w, http.StatusInternalServerError, "Failed to create attribute")
		return
	}

	rec := attributeRecord{
		FieldID:     created.ID,
		OwnerUserID: callerID,
		Delegates:   []string{},
	}
	if err := a.plugin.attributesStore.upsert(rec); err != nil {
		// Best-effort cleanup if metadata persist fails so we don't
		// leave orphaned CPA fields.
		_ = a.plugin.client.Property.DeletePropertyField(a.plugin.cpaGroupID, created.ID)
		a.plugin.client.Log.Error("Failed to persist attribute metadata", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to record attribute owner")
		return
	}

	a.plugin.publishAttributesChanged(callerID)
	response, err := a.plugin.buildAttributeResponseFromField(rec, created, "owner")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load created attribute")
		return
	}
	writeJSON(w, http.StatusCreated, response)
}

func (a *API) handleGetAttribute(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	fieldID := mux.Vars(r)["field_id"]

	rec, ok, err := a.plugin.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	owners, err := a.plugin.ownersStore.list()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	role := callerRoleFor(rec, callerID, contains(owners, callerID))
	if role == "" {
		writeJSONError(w, http.StatusForbidden, "You do not have access to this attribute")
		return
	}
	response, err := a.plugin.buildAttributeResponse(rec, role)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// handleUpdateAttribute accepts a canonical model.PropertyFieldPatch,
// applies it on top of the existing CPAField, re-asserts plugin
// attribution attrs (which the patch is not allowed to drop), then
// validates and persists. Owner authorization is enforced by the
// `ownerOnly` middleware, so the loaded record is available on the
// request context.
func (a *API) handleUpdateAttribute(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())

	var patch model.PropertyFieldPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if patch.Name != nil {
		trimmed := strings.TrimSpace(*patch.Name)
		patch.Name = &trimmed
	}
	if err := patch.IsValid(); err != nil {
		if appErr, ok := err.(*model.AppError); ok {
			writeJSONError(w, http.StatusBadRequest, appErr.Message)
			return
		}
		writeJSONError(w, http.StatusBadRequest, "Invalid patch")
		return
	}

	// Field type changes are not supported after creation; silently
	// ignore type in the patch instead of failing so well-meaning
	// callers that round-trip the field don't get errors.
	patch.Type = nil

	existing, err := a.plugin.client.Property.GetPropertyField(a.plugin.cpaGroupID, rec.FieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute")
		return
	}
	cpaField, err := model.NewCPAFieldFromPropertyField(existing)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to parse attribute")
		return
	}

	if err := cpaField.Patch(&patch); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Re-assert plugin attribution after patching so a malicious or
	// stale client cannot toggle protection or hijack source plugin id.
	cpaField.Attrs.Protected = true
	cpaField.Attrs.SourcePluginID = manifest.Id

	if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
		writeJSONError(w, http.StatusBadRequest, appErr.Message)
		return
	}

	pf, err := toRPCSafePropertyField(cpaField)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to encode attribute")
		return
	}
	if err := model.ValidatePropertyFieldAccessMode(pf); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	updated, err := a.plugin.client.Property.UpdatePropertyField(a.plugin.cpaGroupID, pf)
	if err != nil {
		a.plugin.client.Log.Error("Failed to update CPA field", "error", err.Error(), "field_id", rec.FieldID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to update attribute")
		return
	}

	a.plugin.publishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	response, err := a.plugin.buildAttributeResponseFromField(rec, updated, "owner")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load updated attribute")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *API) handleDeleteAttribute(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())

	if err := a.plugin.client.Property.DeletePropertyField(a.plugin.cpaGroupID, rec.FieldID); err != nil {
		a.plugin.client.Log.Error("Failed to delete CPA field", "error", err.Error(), "field_id", rec.FieldID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to delete attribute")
		return
	}
	if err := a.plugin.attributesStore.remove(rec.FieldID); err != nil {
		a.plugin.client.Log.Error("Failed to remove attribute metadata", "error", err.Error(), "field_id", rec.FieldID)
		// The CPA field is already gone; surface 500 so the UI can
		// reload from server state.
		writeJSONError(w, http.StatusInternalServerError, "Attribute deleted but metadata cleanup failed")
		return
	}

	a.plugin.publishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *API) handleListDelegates(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.plugin.hydrateUsers(rec.Delegates)})
}

func (a *API) handleAddDelegate(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	rec, _ := attributeRecordFromContext(r.Context())

	var req addDelegateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !model.IsValidId(req.UserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	if req.UserID == rec.OwnerUserID {
		writeJSONError(w, http.StatusBadRequest, "Owner is already implicit; cannot delegate to self")
		return
	}

	user, err := a.plugin.client.User.Get(req.UserID)
	if err != nil || user == nil || user.DeleteAt != 0 {
		writeJSONError(w, http.StatusBadRequest, "User does not exist")
		return
	}

	wasDelegate := contains(rec.Delegates, req.UserID)
	updated, err := a.plugin.attributesStore.addDelegate(rec.FieldID, req.UserID)
	if err != nil {
		a.plugin.client.Log.Error("Failed to add delegate", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to add delegate")
		return
	}
	if !wasDelegate {
		a.plugin.publishAccessChanged(req.UserID)
		a.plugin.publishAttributesChanged(req.UserID, callerID)
	}
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.plugin.hydrateUsers(updated.Delegates)})
}

func (a *API) handleRemoveDelegate(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	rec, _ := attributeRecordFromContext(r.Context())
	userID := mux.Vars(r)["user_id"]

	if !model.IsValidId(userID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}

	wasDelegate := contains(rec.Delegates, userID)
	updated, err := a.plugin.attributesStore.removeDelegate(rec.FieldID, userID)
	if err != nil {
		a.plugin.client.Log.Error("Failed to remove delegate", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to remove delegate")
		return
	}
	if wasDelegate {
		// Recompute their delegate-anywhere status to potentially hide
		// the product-switcher entry.
		a.plugin.publishAccessChanged(userID)
		a.plugin.publishAttributesChanged(userID, callerID)
	}
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.plugin.hydrateUsers(updated.Delegates)})
}

// callerRoleFor returns "owner" if the caller created this attribute
// (and is still in the owners list), "delegate" if the caller is in
// the attribute's delegates list, or "" if they have no access.
func callerRoleFor(rec attributeRecord, callerID string, callerIsOwner bool) string {
	if callerIsOwner && rec.OwnerUserID == callerID {
		return "owner"
	}
	if contains(rec.Delegates, callerID) {
		return "delegate"
	}
	return ""
}

// toRPCSafePropertyField converts a CPAField into a PropertyField whose
// `Attrs` map contains only gob-encodable values. The canonical
// `CPAField.ToPropertyField()` puts the typed
// `model.PropertyOptions[*CustomProfileAttributesSelectOption]` slice
// directly into `attrs["options"]`; the plugin RPC layer (which uses
// encoding/gob) doesn't have that generic type registered and refuses
// to encode it. JSON-roundtripping the attrs flattens every value into
// plain []any / map[string]any / scalar types that gob handles.
func toRPCSafePropertyField(cpaField *model.CPAField) (*model.PropertyField, error) {
	pf := cpaField.ToPropertyField()
	raw, err := json.Marshal(pf.Attrs)
	if err != nil {
		return nil, errors.Wrap(err, "failed to marshal CPA field attrs")
	}
	var attrs model.StringInterface
	if err := json.Unmarshal(raw, &attrs); err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal CPA field attrs")
	}
	pf.Attrs = attrs
	return pf, nil
}

// repairAttributeProtection walks every CPA field tracked in the
// plugin KV store and ensures it carries `attrs.protected = true` and
// `attrs.source_plugin_id = manifest.Id`. This makes the plugin
// self-healing: fields created before protection was added (or
// inadvertently stripped) get re-locked on the next activation so the
// System Console can no longer mutate them. We patch through the
// canonical CPAField path so the access-control layer signs off on
// each update -- if a field is already protected by some other
// plugin, the call fails fast and we simply log it.
func (p *Plugin) repairAttributeProtection() error {
	records, err := p.attributesStore.listAll()
	if err != nil {
		return errors.Wrap(err, "failed to list attribute records")
	}

	var firstErr error
	for _, rec := range records {
		field, err := p.client.Property.GetPropertyField(p.cpaGroupID, rec.FieldID)
		if err != nil {
			p.client.Log.Warn("Skipping protection repair for missing field",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		cpaField, err := model.NewCPAFieldFromPropertyField(field)
		if err != nil {
			p.client.Log.Warn("Skipping protection repair for unparseable field",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		// Already in the desired state -- nothing to do.
		if cpaField.Attrs.Protected && cpaField.Attrs.SourcePluginID == manifest.Id {
			continue
		}

		// If the field is already claimed by another plugin we must
		// not touch it; surface a warning so the operator can clean up.
		if cpaField.Attrs.SourcePluginID != "" && cpaField.Attrs.SourcePluginID != manifest.Id {
			p.client.Log.Warn("Refusing to repair attribute owned by another plugin",
				"field_id", rec.FieldID,
				"source_plugin_id", cpaField.Attrs.SourcePluginID)
			continue
		}

		cpaField.Attrs.Protected = true
		cpaField.Attrs.SourcePluginID = manifest.Id

		if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
			p.client.Log.Warn("Skipping protection repair after validation failure",
				"field_id", rec.FieldID, "error", appErr.Error())
			continue
		}

		pf, err := toRPCSafePropertyField(cpaField)
		if err != nil {
			p.client.Log.Warn("Failed to encode attribute for repair",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		if _, err := p.client.Property.UpdatePropertyField(p.cpaGroupID, pf); err != nil {
			p.client.Log.Warn("Failed to repair attribute protection",
				"field_id", rec.FieldID, "error", err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		p.client.Log.Info("Marked attribute as plugin-protected",
			"field_id", rec.FieldID, "name", cpaField.Name)
	}

	return firstErr
}

// callerIsOwnerOf is the strict authorization check used by mutating
// endpoints: caller must be the recorded owner AND still be in the
// global attribute owners list.
func (p *Plugin) callerIsOwnerOf(callerID string, rec attributeRecord) bool {
	if rec.OwnerUserID != callerID {
		return false
	}
	owners, err := p.ownersStore.list()
	if err != nil {
		p.client.Log.Error("Failed to verify owner status", "error", err.Error())
		return false
	}
	return contains(owners, callerID)
}

// buildAttributeResponse fetches the live CPA schema and wraps it in
// the plugin's delegation envelope.
func (p *Plugin) buildAttributeResponse(rec attributeRecord, callerRole string) (attributeResponse, error) {
	field, err := p.client.Property.GetPropertyField(p.cpaGroupID, rec.FieldID)
	if err != nil {
		return attributeResponse{}, err
	}
	return p.buildAttributeResponseFromField(rec, field, callerRole)
}

func (p *Plugin) buildAttributeResponseFromField(rec attributeRecord, field *model.PropertyField, callerRole string) (attributeResponse, error) {
	cpaField, err := model.NewCPAFieldFromPropertyField(field)
	if err != nil {
		return attributeResponse{}, errors.Wrap(err, "failed to convert PropertyField to CPAField")
	}
	return attributeResponse{
		CPAField:   cpaField,
		Owner:      p.userBriefForID(rec.OwnerUserID),
		Delegates:  p.hydrateUsers(rec.Delegates),
		CallerRole: callerRole,
	}, nil
}

func (p *Plugin) hydrateUsers(ids []string) []userBrief {
	out := make([]userBrief, 0, len(ids))
	for _, id := range ids {
		brief := p.userBriefForID(id)
		if brief == nil {
			continue
		}
		out = append(out, *brief)
	}
	return out
}

func (p *Plugin) userBriefForID(id string) *userBrief {
	if id == "" {
		return nil
	}
	user, err := p.client.User.Get(id)
	if err != nil || user == nil {
		return nil
	}
	return &userBrief{
		UserID:    user.Id,
		Username:  user.Username,
		Email:     user.Email,
		FirstName: user.FirstName,
		LastName:  user.LastName,
		Nickname:  user.Nickname,
	}
}
