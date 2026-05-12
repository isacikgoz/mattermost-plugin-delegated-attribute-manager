// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
)

// ownerView is the JSON payload returned to the System Console UI
// for a single attribute owner.
type ownerView struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
}

type ownersResponse struct {
	Owners []ownerView `json:"owners"`
}

type ownerRequest struct {
	UserID string `json:"user_id"`
}

// meResponse describes what the calling user is allowed to do inside
// the plugin. The webapp uses this both to gate the product-switcher
// entry and to decide whether to show owner-only UI affordances.
type meResponse struct {
	IsOwner             bool `json:"is_owner"`
	IsDelegate          bool `json:"is_delegate"`
	CanCreateAttributes bool `json:"can_create_attributes"`
}

// handleGetMe is read-only and intentionally not audited.
func (a *API) handleGetMe(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	isOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		a.deps.Client().Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}

	isDelegate := false
	if !isOwner {
		isDelegate, err = a.deps.AttributesStore().HasAnyDelegation(callerID)
		if err != nil {
			a.deps.Client().Log.Error("Failed to check delegations", "error", err.Error())
			writeJSONError(w, http.StatusInternalServerError, "Failed to compute access")
			return
		}
	}

	writeJSON(w, http.StatusOK, meResponse{
		IsOwner:             isOwner,
		IsDelegate:          isDelegate,
		CanCreateAttributes: isOwner,
	})
}

func (a *API) handleListOwners(w http.ResponseWriter, _ *http.Request) {
	ids, err := a.deps.OwnersStore().List()
	if err != nil {
		a.deps.Client().Log.Error("Failed to list attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

func (a *API) handleAddOwner(w http.ResponseWriter, r *http.Request) {
	auditRec := a.audit.MakeRecord(r, AuditEventOwnerAdded)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectOwner)

	var req ownerRequest
	if err := decodeStrictJSON(r.Body, &req); err != nil {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid request body", err)
		return
	}
	model.AddEventParameterToAuditRec(auditRec, "target_user_id", req.UserID)

	if !model.IsValidId(req.UserID) {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid user_id", errInvalidUserID)
		return
	}

	user, err := a.deps.Client().User.Get(req.UserID)
	if err = safeErr(err); err != nil || user == nil || user.DeleteAt != 0 {
		rejectClient(w, auditRec, http.StatusBadRequest, "User does not exist", errUserDoesNotExist)
		return
	}

	wasOwner, err := a.deps.OwnersStore().Contains(req.UserID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to read attribute owners", err)
		return
	}

	ids, err := a.deps.OwnersStore().Add(req.UserID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to add attribute owner", err, "target_user_id", req.UserID)
		return
	}

	if !wasOwner {
		a.deps.PublishAccessChanged(req.UserID)
	}
	auditRec.Success()
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

func (a *API) handleRemoveOwner(w http.ResponseWriter, r *http.Request) {
	auditRec := a.audit.MakeRecord(r, AuditEventOwnerRemoved)
	defer a.audit.LogRecord(auditRec)
	auditRec.AddEventObjectType(AuditObjectOwner)

	userID := mux.Vars(r)[pathParamUserID]
	model.AddEventParameterToAuditRec(auditRec, "target_user_id", userID)

	if !model.IsValidId(userID) {
		rejectClient(w, auditRec, http.StatusBadRequest, "Invalid user_id", errInvalidUserID)
		return
	}

	wasOwner, err := a.deps.OwnersStore().Contains(userID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to read attribute owners", err)
		return
	}

	ids, err := a.deps.OwnersStore().Remove(userID)
	if err != nil {
		a.serverError(w, auditRec, "Failed to remove attribute owner", err, "target_user_id", userID)
		return
	}

	if wasOwner {
		a.deps.PublishAccessChanged(userID)
	}
	auditRec.Success()
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

// writeOwnersResponse hydrates owner ids into user records and
// emits the standard list response. Unknown ids (e.g., users deleted
// since they were added as an owner) are skipped with a warning so
// the UI still gets a clean list.
func (a *API) writeOwnersResponse(w http.ResponseWriter, ids []string, status int) {
	views := make([]ownerView, 0, len(ids))
	for _, id := range ids {
		user, err := a.deps.Client().User.Get(id)
		if err = safeErr(err); err != nil || user == nil {
			a.deps.Client().Log.Warn("Skipping unknown attribute owner", "user_id", id)
			continue
		}
		views = append(views, ownerView{
			UserID:    user.Id,
			Username:  user.Username,
			Email:     user.Email,
			FirstName: user.FirstName,
			LastName:  user.LastName,
			Nickname:  user.Nickname,
		})
	}
	writeJSON(w, status, ownersResponse{Owners: views})
}
