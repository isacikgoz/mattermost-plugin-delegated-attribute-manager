// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/cpa"
	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// attributeResponse is the JSON envelope sent to the webapp for any
// attribute-shaped response. It embeds the canonical model.CPAField
// so the schema portion stays byte-identical to mattermost-server's
// User Attributes API; the plugin-specific delegation envelope
// (owner, delegates, caller_role) sits alongside it.
type attributeResponse struct {
	*model.CPAField
	Owner      *userBrief  `json:"owner"`
	Delegates  []userBrief `json:"delegates"`
	CallerRole Role        `json:"caller_role"`
}

type listAttributesResponse struct {
	Attributes []attributeResponse `json:"attributes"`
}

type addDelegateRequest struct {
	UserID string `json:"user_id"`
}

type delegatesResponse struct {
	Delegates []userBrief `json:"delegates"`
}

// userBrief is the trimmed user shape returned to the webapp for
// owner and delegate listings. Plugin-local because the public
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
// each annotated with the caller's role. System admins see exactly
// what regular callers see -- the plugin's authorization contract is
// "you only see attributes you are explicitly listed as owner or
// delegate on", regardless of any other role the user holds.
//
// Read-only; not audited.
func (a *API) handleListAttributes(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	records, err := a.deps.AttributesStore().ListAll()
	if err != nil {
		a.deps.Client().Log.Error("Failed to list attributes", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}

	callerIsOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		a.deps.Client().Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to list attributes")
		return
	}

	out := make([]attributeResponse, 0, len(records))
	for _, rec := range records {
		role := roleFor(rec, callerID, callerIsOwner)
		if role == RoleNone {
			continue
		}
		response, err := a.buildAttributeResponse(rec, role)
		if err != nil {
			a.deps.Client().Log.Warn("Skipping attribute we cannot hydrate",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}
		out = append(out, response)
	}

	writeJSON(w, http.StatusOK, listAttributesResponse{Attributes: out})
}

// handleCreateAttribute creates a CPA field owned by the caller. The
// pipeline is:
//
//  1. Authorize: caller must currently be an attribute owner.
//  2. Sanitize: strip admin-only attrs (LDAP/SAML/managed/value_type/
//     protected/source_plugin_id) so an owner cannot elevate their
//     privileges through the create body.
//  3. Stamp plugin attribution attrs (protected=true,
//     source_plugin_id=manifest.Id) and run canonical validation.
//  4. Create the upstream CPA field via the plugin client.
//  5. Persist the metadata record under a CAS write whose validate
//     callback re-checks owner status -- if an admin demoted the
//     caller mid-flight, the persist aborts and the upstream field
//     is best-effort cleaned up.
//  6. Audit the outcome.
func (a *API) handleCreateAttribute(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	auditRec := a.audit.MakeRecord(r, AuditEventAttrCreated)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectAttribute)

	isOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to read attribute owners", err)
		return
	}
	if !isOwner {
		rejectClient(w, auditRec, http.StatusForbidden, "Only attribute owners can create attributes", errCallerNotOwner)
		return
	}

	var cpaField model.CPAField
	if err := json.NewDecoder(r.Body).Decode(&cpaField); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid request body", err)
		return
	}

	cpa.SanitizeOwnerSubmission(&cpaField)
	cpaField.Name = strings.TrimSpace(cpaField.Name)
	cpaField.GroupID = a.deps.CPAGroupID()
	cpaField.Attrs.Protected = true
	cpaField.Attrs.SourcePluginID = a.deps.PluginID()
	if cpaField.Attrs.Visibility == "" {
		cpaField.Attrs.Visibility = model.CustomProfileAttributesVisibilityAlways
	}
	model.AddEventParameterToAuditRec(auditRec, "name", cpaField.Name)
	model.AddEventParameterToAuditRec(auditRec, "type", string(cpaField.Type))

	if !cpa.IsSupportedFieldType(cpaField.Type) {
		rejectClient(w, auditRec, http.StatusBadRequest,
			"Attribute type is not supported (allowed: text, select, multiselect)",
			errFieldTypeUnsupported)
		return
	}

	if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, appErr.Message, appErr)
		return
	}

	pf, err := cpa.ToRPCSafePropertyField(&cpaField)
	if err != nil {
		a.serverError(w, auditRec, "Failed to encode attribute", err)
		return
	}
	if err := model.ValidatePropertyFieldAccessMode(pf); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid access mode", err)
		return
	}

	created, err := a.deps.Client().Property.CreatePropertyField(pf)
	if err = safeErr(err); err != nil {
		a.serverError(w, auditRec, "Failed to create attribute", err, "name", cpaField.Name)
		return
	}
	model.AddEventParameterToAuditRec(auditRec, "field_id", created.ID)

	rec := store.Record{
		FieldID:     created.ID,
		OwnerUserID: callerID,
		Delegates:   []string{},
	}

	persistErr := a.deps.AttributesStore().Add(rec, a.requireOwnerInsideCAS(callerID))
	if persistErr != nil {
		// Best-effort cleanup so a failed persist does not leave an
		// orphaned CPA field with no plugin metadata.
		_ = a.deps.Client().Property.DeletePropertyField(a.deps.CPAGroupID(), created.ID)
		a.serverError(w, auditRec, "Failed to record attribute owner", persistErr, "field_id", created.ID)
		return
	}

	a.deps.PublishAttributesChanged(callerID)
	auditRec.Success()
	auditRec.AddEventResultState(created)

	response, err := a.buildAttributeResponseFromField(rec, created, RoleOwner)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load created attribute")
		return
	}
	writeJSON(w, http.StatusCreated, response)
}

// requireOwnerInsideCAS returns a validate callback for use with
// AttributesStore.Add / .AddDelegate. Fetched once per call so the
// closure captures callerID; the closure itself runs inside the CAS
// loop on every retry, making the owner-status check
// TOCTOU-resistant.
func (a *API) requireOwnerInsideCAS(callerID string) func() error {
	return func() error {
		stillOwner, err := a.deps.OwnersStore().Contains(callerID)
		if err != nil {
			return fmt.Errorf("verify owner status: %w", err)
		}
		if !stillOwner {
			return errCallerLostOwner
		}
		return nil
	}
}

func (a *API) handleGetAttribute(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	fieldID := mux.Vars(r)[pathParamFieldID]

	rec, ok, err := a.deps.AttributesStore().Get(fieldID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
		return
	}
	if !ok {
		// Collapse missing-vs-forbidden into a single 403 so callers
		// cannot enumerate the field-id space through differential
		// responses.
		writeJSONError(w, http.StatusForbidden, "Attribute not found or not accessible")
		return
	}
	callerIsOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	role := roleFor(rec, callerID, callerIsOwner)
	if role == RoleNone {
		writeJSONError(w, http.StatusForbidden, "Attribute not found or not accessible")
		return
	}
	response, err := a.buildAttributeResponse(rec, role)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load attribute")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// handleUpdateAttribute applies a model.PropertyFieldPatch to an
// existing field. Owner authorization is enforced by the [API.ownerOnly]
// middleware, so the loaded record is available on the request
// context. The patch is sanitized so an owner cannot inject
// admin-only attrs through the PATCH body. After applying the patch
// we re-assert plugin attribution attrs in case a future Mattermost
// server adds new ones we don't yet know about.
func (a *API) handleUpdateAttribute(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())

	auditRec := a.audit.MakeRecord(r, AuditEventAttrUpdated)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectAttribute)
	model.AddEventParameterToAuditRec(auditRec, "field_id", rec.FieldID)

	var patch model.PropertyFieldPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	cpa.SanitizeOwnerPatch(&patch)

	if patch.Name != nil {
		trimmed := strings.TrimSpace(*patch.Name)
		patch.Name = &trimmed
	}
	if err := patch.IsValid(); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid patch", err)
		return
	}

	// Field type changes are not supported after creation; silently
	// drop type from the patch so well-meaning round-trip clients
	// don't get errors.
	patch.Type = nil
	model.AddEventParameterAuditableToAuditRec(auditRec, "patch", &patch)

	existing, err := a.deps.Client().Property.GetPropertyField(a.deps.CPAGroupID(), rec.FieldID)
	if err = safeErr(err); err != nil {
		a.serverError(w, auditRec, "Failed to load attribute", err)
		return
	}
	auditRec.AddEventPriorState(existing)

	cpaField, err := model.NewCPAFieldFromPropertyField(existing)
	if err != nil {
		a.serverError(w, auditRec, "Failed to parse attribute", err)
		return
	}

	if err := cpaField.Patch(&patch); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid patch", err)
		return
	}

	// Re-assert plugin attribution after patching so a malicious or
	// stale client cannot toggle protection or hijack source plugin
	// id, even if the sanitize step missed a future-added attr.
	cpaField.Attrs.Protected = true
	cpaField.Attrs.SourcePluginID = a.deps.PluginID()

	if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, appErr.Message, appErr)
		return
	}

	pf, err := cpa.ToRPCSafePropertyField(cpaField)
	if err != nil {
		a.serverError(w, auditRec, "Failed to encode attribute", err)
		return
	}
	if err := model.ValidatePropertyFieldAccessMode(pf); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid access mode", err)
		return
	}

	updated, err := a.deps.Client().Property.UpdatePropertyField(a.deps.CPAGroupID(), pf)
	if err = safeErr(err); err != nil {
		a.serverError(w, auditRec, "Failed to update attribute", err, "field_id", rec.FieldID)
		return
	}

	a.deps.PublishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	auditRec.Success()
	auditRec.AddEventResultState(updated)

	response, err := a.buildAttributeResponseFromField(rec, updated, RoleOwner)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to load updated attribute")
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (a *API) handleDeleteAttribute(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())

	auditRec := a.audit.MakeRecord(r, AuditEventAttrDeleted)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectAttribute)
	model.AddEventParameterToAuditRec(auditRec, "field_id", rec.FieldID)

	// Capture the pre-delete state for the audit prior_state. If
	// this fails we still attempt the delete -- the audit just won't
	// have prior_state populated.
	if existing, err := a.deps.Client().Property.GetPropertyField(a.deps.CPAGroupID(), rec.FieldID); safeErr(err) == nil && existing != nil {
		auditRec.AddEventPriorState(existing)
	}

	if err := safeErr(a.deps.Client().Property.DeletePropertyField(a.deps.CPAGroupID(), rec.FieldID)); err != nil {
		a.serverError(w, auditRec, "Failed to delete attribute", err, "field_id", rec.FieldID)
		return
	}
	if err := a.deps.AttributesStore().Remove(rec.FieldID); err != nil {
		// The CPA field is already gone; surface 500 so the UI can
		// reload from server state.
		a.serverError(w, auditRec, "Attribute deleted but metadata cleanup failed", err, "field_id", rec.FieldID)
		return
	}

	a.deps.PublishAttributesChanged(append([]string{rec.OwnerUserID}, rec.Delegates...)...)
	auditRec.Success()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleListDelegates is read-only; not audited.
func (a *API) handleListDelegates(w http.ResponseWriter, r *http.Request) {
	rec, _ := attributeRecordFromContext(r.Context())
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.hydrateUsers(rec.Delegates)})
}

func (a *API) handleAddDelegate(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	rec, _ := attributeRecordFromContext(r.Context())

	auditRec := a.audit.MakeRecord(r, AuditEventDelegateAdded)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectDelegate)
	model.AddEventParameterToAuditRec(auditRec, "field_id", rec.FieldID)

	var req addDelegateRequest
	if err := decodeStrictJSON(r.Body, &req); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	model.AddEventParameterToAuditRec(auditRec, "target_user_id", req.UserID)

	if !model.IsValidId(req.UserID) {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid user_id", errInvalidUserID)
		return
	}
	if req.UserID == rec.OwnerUserID {
		rejectClient(w, auditRec, http.StatusBadRequest,
			"Owner is implicit; cannot delegate to self", errCannotDelegateToSelf)
		return
	}

	user, err := a.deps.Client().User.Get(req.UserID)
	if err = safeErr(err); err != nil || user == nil || user.DeleteAt != 0 {
		rejectClient(w, auditRec, http.StatusBadRequest, "User does not exist", errUserDoesNotExist)
		return
	}

	wasDelegate := slices.Contains(rec.Delegates, req.UserID)
	updated, err := a.deps.AttributesStore().AddDelegate(rec.FieldID, req.UserID, a.requireOwnerInsideCAS(callerID))
	if err != nil {
		a.serverError(w, auditRec, "Failed to add delegate", err)
		return
	}
	if !wasDelegate {
		a.deps.PublishAccessChanged(req.UserID)
		a.deps.PublishAttributesChanged(req.UserID, callerID)
	}
	auditRec.Success()
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.hydrateUsers(updated.Delegates)})
}

func (a *API) handleRemoveDelegate(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())
	rec, _ := attributeRecordFromContext(r.Context())
	userID := mux.Vars(r)[pathParamUserID]

	auditRec := a.audit.MakeRecord(r, AuditEventDelegateRemoved)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectDelegate)
	model.AddEventParameterToAuditRec(auditRec, "field_id", rec.FieldID)
	model.AddEventParameterToAuditRec(auditRec, "target_user_id", userID)

	if !model.IsValidId(userID) {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid user_id", errInvalidUserID)
		return
	}

	wasDelegate := slices.Contains(rec.Delegates, userID)
	updated, err := a.deps.AttributesStore().RemoveDelegate(rec.FieldID, userID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to remove delegate", err)
		return
	}
	if wasDelegate {
		a.deps.PublishAccessChanged(userID)
		a.deps.PublishAttributesChanged(userID, callerID)
	}
	auditRec.Success()
	writeJSON(w, http.StatusOK, delegatesResponse{Delegates: a.hydrateUsers(updated.Delegates)})
}

// buildAttributeResponse fetches the live CPA schema for rec and
// wraps it in the plugin's delegation envelope.
func (a *API) buildAttributeResponse(rec store.Record, callerRole Role) (attributeResponse, error) {
	field, err := a.deps.Client().Property.GetPropertyField(a.deps.CPAGroupID(), rec.FieldID)
	if err = safeErr(err); err != nil {
		return attributeResponse{}, err
	}
	return a.buildAttributeResponseFromField(rec, field, callerRole)
}

// buildAttributeResponseFromField wraps an already-loaded
// PropertyField in the delegation envelope.
func (a *API) buildAttributeResponseFromField(rec store.Record, field *model.PropertyField, callerRole Role) (attributeResponse, error) {
	cpaField, err := model.NewCPAFieldFromPropertyField(field)
	if err != nil {
		return attributeResponse{}, fmt.Errorf("convert PropertyField to CPAField: %w", err)
	}
	return attributeResponse{
		CPAField:   cpaField,
		Owner:      a.userBriefForID(rec.OwnerUserID),
		Delegates:  a.hydrateUsers(rec.Delegates),
		CallerRole: callerRole,
	}, nil
}

// hydrateUsers maps a slice of user ids to userBriefs, silently
// dropping ids that no longer resolve to a live user.
func (a *API) hydrateUsers(ids []string) []userBrief {
	out := make([]userBrief, 0, len(ids))
	for _, id := range ids {
		if brief := a.userBriefForID(id); brief != nil {
			out = append(out, *brief)
		}
	}
	return out
}

// userBriefForID returns nil if the user does not exist or cannot be
// fetched. Callers should treat nil as "skip this row" rather than
// surfacing an error -- partial hydration is preferable to failing
// the whole list response because of one missing user.
func (a *API) userBriefForID(id string) *userBrief {
	if id == "" {
		return nil
	}
	user, err := a.deps.Client().User.Get(id)
	if err = safeErr(err); err != nil || user == nil {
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
