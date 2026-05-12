// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
)

// attributeOption mirrors the public option shape used by Mattermost
// CPA fields, but with an optional ID (set on read, ignored on create).
type attributeOption struct {
	ID    string `json:"id,omitempty"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// attributeView is the JSON response describing one attribute. It
// flattens the most useful CPA attrs so the webapp does not have to
// reach into the generic `attrs` bag.
type attributeView struct {
	FieldID    string            `json:"field_id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Options    []attributeOption `json:"options"`
	AccessMode string            `json:"access_mode"`
	Visibility string            `json:"visibility"`
	Owner      *userBrief        `json:"owner"`
	Delegates  []userBrief       `json:"delegates"`
	CallerRole string            `json:"caller_role"` // "owner" | "delegate" | ""
}

type userBrief struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	Email     string `json:"email,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
}

type listAttributesResponse struct {
	Attributes []attributeView `json:"attributes"`
}

type createAttributeRequest struct {
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Options    []attributeOption `json:"options"`
	AccessMode string            `json:"access_mode"`
}

type updateAttributeRequest struct {
	Name       *string            `json:"name,omitempty"`
	Options    *[]attributeOption `json:"options,omitempty"`
	AccessMode *string            `json:"access_mode,omitempty"`
}

type addDelegateRequest struct {
	UserID string `json:"user_id"`
}

// validFieldTypes enumerates the CPA field types we accept on create.
// Date/select/multiselect/user/multiuser are all valid Mattermost CPA
// types per `model.PropertyFieldType*`.
var validFieldTypes = map[string]model.PropertyFieldType{
	string(model.PropertyFieldTypeText):        model.PropertyFieldTypeText,
	string(model.PropertyFieldTypeSelect):      model.PropertyFieldTypeSelect,
	string(model.PropertyFieldTypeMultiselect): model.PropertyFieldTypeMultiselect,
	string(model.PropertyFieldTypeDate):        model.PropertyFieldTypeDate,
	string(model.PropertyFieldTypeUser):        model.PropertyFieldTypeUser,
	string(model.PropertyFieldTypeMultiuser):   model.PropertyFieldTypeMultiuser,
}

// validAccessModes lists the access mode strings the plugin accepts.
// Empty string means "public" (Mattermost's default). source/shared are
// pass-through to the Property API.
var validAccessModes = map[string]bool{
	model.PropertyAccessModePublic:     true,
	model.PropertyAccessModeSourceOnly: true,
	model.PropertyAccessModeSharedOnly: true,
}

// handleListAttributes returns every attribute the caller can manage,
// each annotated with the caller's role ("owner" or "delegate").
// System admins get the same view as if they were a regular caller —
// they only see attributes for which they are explicitly listed as
// owner or delegate, which keeps the workspace honest about the
// delegated-management contract. Admins still have unrestricted access
// through System Console > User Attributes.
func (p *Plugin) handleListAttributes(w http.ResponseWriter, callerID string) {
	records, err := p.attributesStore.listAll()
	if err != nil {
		p.client.Log.Error("Failed to list attributes", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}

	owners, err := p.ownersStore.list()
	if err != nil {
		p.client.Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}
	callerIsOwner := contains(owners, callerID)

	views := make([]attributeView, 0, len(records))
	for _, rec := range records {
		role := callerRoleFor(rec, callerID, callerIsOwner)
		if role == "" {
			continue
		}
		view, viewErr := p.buildAttributeView(rec, role)
		if viewErr != nil {
			p.client.Log.Warn("Skipping attribute we cannot hydrate",
				"field_id", rec.FieldID, "error", viewErr.Error())
			continue
		}
		views = append(views, view)
	}

	writeJSON(w, http.StatusOK, listAttributesResponse{Attributes: views})
}

func (p *Plugin) handleCreateAttribute(w http.ResponseWriter, r *http.Request, callerID string) {
	owners, err := p.ownersStore.list()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	if !contains(owners, callerID) {
		writeJSONError(w, http.StatusForbidden, "Only attribute owners can create attributes")
		return
	}

	var req createAttributeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name is required")
		return
	}
	fieldType, ok := validFieldTypes[req.Type]
	if !ok {
		writeJSONError(w, http.StatusBadRequest, "Unsupported attribute type")
		return
	}
	accessMode := req.AccessMode
	if !validAccessModes[accessMode] {
		writeJSONError(w, http.StatusBadRequest, "Invalid access_mode")
		return
	}
	if accessMode == model.PropertyAccessModeSharedOnly &&
		fieldType != model.PropertyFieldTypeSelect &&
		fieldType != model.PropertyFieldTypeMultiselect {
		writeJSONError(w, http.StatusBadRequest, "shared_only is only valid for select/multiselect")
		return
	}
	if (fieldType == model.PropertyFieldTypeSelect || fieldType == model.PropertyFieldTypeMultiselect) &&
		len(req.Options) == 0 {
		writeJSONError(w, http.StatusBadRequest, "select/multiselect attributes require at least one option")
		return
	}

	field := &model.PropertyField{
		GroupID: p.cpaGroupID,
		Name:    name,
		Type:    fieldType,
		Attrs: model.StringInterface{
			model.CustomProfileAttributesPropertyAttrsVisibility: model.CustomProfileAttributesVisibilityAlways,
			model.PropertyAttrsAccessMode:                        accessMode,
			// Plugin attribution lets us identify fields we manage in
			// case operators inspect the CPA store directly.
			model.PropertyAttrsSourcePluginID: manifest.Id,
		},
	}
	if fieldType == model.PropertyFieldTypeSelect || fieldType == model.PropertyFieldTypeMultiselect {
		field.Attrs[model.PropertyFieldAttributeOptions] = optionsForCreate(req.Options)
	}

	created, err := p.client.Property.CreatePropertyField(field)
	if err != nil {
		p.client.Log.Error("Failed to create CPA field", "error", err.Error(), "name", name)
		writeJSONError(w, http.StatusInternalServerError, "Failed to create attribute")
		return
	}

	rec := attributeRecord{
		FieldID:     created.ID,
		OwnerUserID: callerID,
		Delegates:   []string{},
	}
	if err := p.attributesStore.upsert(rec); err != nil {
		// Best-effort cleanup if metadata persist fails so we do not
		// leave orphaned CPA fields around.
		_ = p.client.Property.DeletePropertyField(p.cpaGroupID, created.ID)
		p.client.Log.Error("Failed to persist attribute metadata", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to record attribute owner")
		return
	}

	p.publishAttributesChanged(callerID)
	view, _ := p.buildAttributeView(rec, "owner")
	writeJSON(w, http.StatusCreated, view)
}

func (p *Plugin) handleGetAttribute(w http.ResponseWriter, callerID, fieldID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	owners, err := p.ownersStore.list()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	role := callerRoleFor(rec, callerID, contains(owners, callerID))
	if role == "" {
		writeJSONError(w, http.StatusForbidden, "You do not have access to this attribute")
		return
	}
	view, err := p.buildAttributeView(rec, role)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (p *Plugin) handleUpdateAttribute(w http.ResponseWriter, r *http.Request, callerID, fieldID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	if !p.callerIsOwnerOf(callerID, rec) {
		writeJSONError(w, http.StatusForbidden, "Only the attribute owner can edit this attribute")
		return
	}

	var req updateAttributeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	field, err := p.client.Property.GetPropertyField(p.cpaGroupID, fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute")
		return
	}
	if field.Attrs == nil {
		field.Attrs = model.StringInterface{}
	}

	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			writeJSONError(w, http.StatusBadRequest, "Name cannot be empty")
			return
		}
		field.Name = trimmed
	}
	if req.AccessMode != nil {
		mode := *req.AccessMode
		if !validAccessModes[mode] {
			writeJSONError(w, http.StatusBadRequest, "Invalid access_mode")
			return
		}
		if mode == model.PropertyAccessModeSharedOnly &&
			field.Type != model.PropertyFieldTypeSelect &&
			field.Type != model.PropertyFieldTypeMultiselect {
			writeJSONError(w, http.StatusBadRequest, "shared_only is only valid for select/multiselect")
			return
		}
		field.Attrs[model.PropertyAttrsAccessMode] = mode
	}
	if req.Options != nil {
		if field.Type != model.PropertyFieldTypeSelect && field.Type != model.PropertyFieldTypeMultiselect {
			writeJSONError(w, http.StatusBadRequest, "Options can only be set on select/multiselect attributes")
			return
		}
		if len(*req.Options) == 0 {
			writeJSONError(w, http.StatusBadRequest, "select/multiselect attributes require at least one option")
			return
		}
		field.Attrs[model.PropertyFieldAttributeOptions] = optionsForUpdate(*req.Options)
	}

	if _, err := p.client.Property.UpdatePropertyField(p.cpaGroupID, field); err != nil {
		p.client.Log.Error("Failed to update CPA field", "error", err.Error(), "field_id", fieldID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to update attribute")
		return
	}

	p.publishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	view, err := p.buildAttributeView(rec, "owner")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load updated attribute")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (p *Plugin) handleDeleteAttribute(w http.ResponseWriter, callerID, fieldID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	if !p.callerIsOwnerOf(callerID, rec) {
		writeJSONError(w, http.StatusForbidden, "Only the attribute owner can delete this attribute")
		return
	}

	if err := p.client.Property.DeletePropertyField(p.cpaGroupID, fieldID); err != nil {
		p.client.Log.Error("Failed to delete CPA field", "error", err.Error(), "field_id", fieldID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to delete attribute")
		return
	}
	if err := p.attributesStore.remove(fieldID); err != nil {
		p.client.Log.Error("Failed to remove attribute metadata", "error", err.Error(), "field_id", fieldID)
		// The CPA field is already gone; surface 500 so the UI can
		// reload from server state.
		writeJSONError(w, http.StatusInternalServerError, "Attribute deleted but metadata cleanup failed")
		return
	}

	p.publishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (p *Plugin) handleListDelegates(w http.ResponseWriter, callerID, fieldID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	if !p.callerIsOwnerOf(callerID, rec) {
		writeJSONError(w, http.StatusForbidden, "Only the attribute owner can manage delegates")
		return
	}
	writeJSON(w, http.StatusOK, map[string][]userBrief{"delegates": p.hydrateUsers(rec.Delegates)})
}

func (p *Plugin) handleAddDelegate(w http.ResponseWriter, r *http.Request, callerID, fieldID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	if !p.callerIsOwnerOf(callerID, rec) {
		writeJSONError(w, http.StatusForbidden, "Only the attribute owner can manage delegates")
		return
	}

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

	user, err := p.client.User.Get(req.UserID)
	if err != nil || user == nil || user.DeleteAt != 0 {
		writeJSONError(w, http.StatusBadRequest, "User does not exist")
		return
	}

	wasDelegate := contains(rec.Delegates, req.UserID)
	rec, err = p.attributesStore.addDelegate(fieldID, req.UserID)
	if err != nil {
		p.client.Log.Error("Failed to add delegate", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to add delegate")
		return
	}
	if !wasDelegate {
		p.publishAccessChanged(req.UserID)
		p.publishAttributesChanged(req.UserID, callerID)
	}
	writeJSON(w, http.StatusOK, map[string][]userBrief{"delegates": p.hydrateUsers(rec.Delegates)})
}

func (p *Plugin) handleRemoveDelegate(w http.ResponseWriter, callerID, fieldID, userID string) {
	rec, ok, err := p.attributesStore.get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		writeJSONError(w, http.StatusNotFound, "Attribute not found")
		return
	}
	if !p.callerIsOwnerOf(callerID, rec) {
		writeJSONError(w, http.StatusForbidden, "Only the attribute owner can manage delegates")
		return
	}
	if !model.IsValidId(userID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}

	wasDelegate := contains(rec.Delegates, userID)
	rec, err = p.attributesStore.removeDelegate(fieldID, userID)
	if err != nil {
		p.client.Log.Error("Failed to remove delegate", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to remove delegate")
		return
	}
	if wasDelegate {
		// Recompute their delegate-anywhere status to potentially hide
		// the product-switcher entry.
		p.publishAccessChanged(userID)
		p.publishAttributesChanged(userID, callerID)
	}
	writeJSON(w, http.StatusOK, map[string][]userBrief{"delegates": p.hydrateUsers(rec.Delegates)})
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

// buildAttributeView hydrates a record with the live CPA field schema
// and user briefs so the webapp does not need to make a second call.
func (p *Plugin) buildAttributeView(rec attributeRecord, callerRole string) (attributeView, error) {
	field, err := p.client.Property.GetPropertyField(p.cpaGroupID, rec.FieldID)
	if err != nil {
		return attributeView{}, err
	}
	view := attributeView{
		FieldID:    rec.FieldID,
		Name:       field.Name,
		Type:       string(field.Type),
		Options:    extractOptionViews(field.Attrs),
		AccessMode: stringAttr(field.Attrs, model.PropertyAttrsAccessMode),
		Visibility: stringAttr(field.Attrs, model.CustomProfileAttributesPropertyAttrsVisibility),
		Owner:      p.userBriefForID(rec.OwnerUserID),
		Delegates:  p.hydrateUsers(rec.Delegates),
		CallerRole: callerRole,
	}
	return view, nil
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

// optionsForCreate maps the request options into the `[]any` shape the
// Property API expects. IDs are intentionally dropped on create so
// Mattermost generates fresh option IDs.
func optionsForCreate(in []attributeOption) []interface{} {
	out := make([]interface{}, 0, len(in))
	for _, opt := range in {
		entry := map[string]interface{}{"name": opt.Name}
		if opt.Color != "" {
			entry["color"] = opt.Color
		}
		out = append(out, entry)
	}
	return out
}

// optionsForUpdate preserves existing option IDs while letting callers
// add/remove options. The Property API accepts a mix of `{id,name}`
// for existing options and `{name}` for new ones; new options receive
// freshly generated IDs.
func optionsForUpdate(in []attributeOption) []interface{} {
	out := make([]interface{}, 0, len(in))
	for _, opt := range in {
		entry := map[string]interface{}{"name": opt.Name}
		if opt.ID != "" {
			entry["id"] = opt.ID
		}
		if opt.Color != "" {
			entry["color"] = opt.Color
		}
		out = append(out, entry)
	}
	return out
}

func extractOptionViews(attrs model.StringInterface) []attributeOption {
	if attrs == nil {
		return []attributeOption{}
	}
	raw, ok := attrs[model.PropertyFieldAttributeOptions]
	if !ok {
		return []attributeOption{}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return []attributeOption{}
	}
	var generic []map[string]interface{}
	if err := json.Unmarshal(encoded, &generic); err != nil {
		return []attributeOption{}
	}
	out := make([]attributeOption, 0, len(generic))
	for _, opt := range generic {
		view := attributeOption{}
		if id, ok := opt["id"].(string); ok {
			view.ID = id
		}
		if name, ok := opt["name"].(string); ok {
			view.Name = name
		}
		if color, ok := opt["color"].(string); ok {
			view.Color = color
		}
		out = append(out, view)
	}
	return out
}

func stringAttr(attrs model.StringInterface, key string) string {
	if attrs == nil {
		return ""
	}
	if v, ok := attrs[key].(string); ok {
		return v
	}
	return ""
}
