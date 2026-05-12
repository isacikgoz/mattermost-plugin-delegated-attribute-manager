// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
)

// ownerView is the JSON payload returned to the System Console UI for
// a single attribute owner.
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

// handleGetMe answers `GET /api/v1/me` (and the legacy
// `/api/v1/owners/me` alias) with the calling user's role flags.
func (a *API) handleGetMe(w http.ResponseWriter, r *http.Request) {
	callerID := callerIDFromContext(r.Context())

	ids, err := a.plugin.ownersStore.list()
	if err != nil {
		a.plugin.client.Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	isOwner := contains(ids, callerID)

	isDelegate := false
	if !isOwner {
		isDelegate, err = a.plugin.attributesStore.hasAnyDelegation(callerID)
		if err != nil {
			a.plugin.client.Log.Error("Failed to check delegations", "error", err.Error())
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
	ids, err := a.plugin.ownersStore.list()
	if err != nil {
		a.plugin.client.Log.Error("Failed to list attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

func (a *API) handleAddOwner(w http.ResponseWriter, r *http.Request) {
	var req ownerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !model.IsValidId(req.UserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}

	user, err := a.plugin.client.User.Get(req.UserID)
	if err != nil || user == nil || user.DeleteAt != 0 {
		writeJSONError(w, http.StatusBadRequest, "User does not exist")
		return
	}

	before, err := a.plugin.ownersStore.list()
	if err != nil {
		a.plugin.client.Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to add attribute owner")
		return
	}

	ids, err := a.plugin.ownersStore.add(req.UserID)
	if err != nil {
		a.plugin.client.Log.Error("Failed to add attribute owner", "error", err.Error(), "user_id", req.UserID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to add attribute owner")
		return
	}
	if !contains(before, req.UserID) {
		a.plugin.publishAccessChanged(req.UserID)
	}
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

func (a *API) handleRemoveOwner(w http.ResponseWriter, r *http.Request) {
	userID := mux.Vars(r)["user_id"]
	if !model.IsValidId(userID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}

	before, err := a.plugin.ownersStore.list()
	if err != nil {
		a.plugin.client.Log.Error("Failed to read attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to remove attribute owner")
		return
	}

	ids, err := a.plugin.ownersStore.remove(userID)
	if err != nil {
		a.plugin.client.Log.Error("Failed to remove attribute owner", "error", err.Error(), "user_id", userID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to remove attribute owner")
		return
	}
	if contains(before, userID) {
		a.plugin.publishAccessChanged(userID)
	}
	a.writeOwnersResponse(w, ids, http.StatusOK)
}

// publishAccessChanged tells the affected user's connected sessions to
// re-evaluate `/api/v1/me`. Used whenever owner status or delegation
// membership changes for that user.
func (p *Plugin) publishAccessChanged(userID string) {
	p.API.PublishWebSocketEvent(
		wsEventAccessChanged,
		map[string]interface{}{},
		&model.WebsocketBroadcast{UserId: userID},
	)
	// Keep the legacy event alive so older webapp builds (pre-rebuild)
	// still hide/show the product-switcher entry. Newer builds listen
	// for `access_changed` and reuse the same handler.
	p.API.PublishWebSocketEvent(
		wsEventOwnerStatusChanged,
		map[string]interface{}{},
		&model.WebsocketBroadcast{UserId: userID},
	)
}

// publishAttributesChanged broadcasts a notification that the set of
// attributes a user can manage may have changed. Used when fields are
// created/updated/deleted or when delegate membership changes.
func (p *Plugin) publishAttributesChanged(targetUserIDs ...string) {
	for _, userID := range targetUserIDs {
		if userID == "" {
			continue
		}
		p.API.PublishWebSocketEvent(
			wsEventAttributesChanged,
			map[string]interface{}{},
			&model.WebsocketBroadcast{UserId: userID},
		)
	}
}

func (a *API) writeOwnersResponse(w http.ResponseWriter, ids []string, status int) {
	views := make([]ownerView, 0, len(ids))
	for _, id := range ids {
		user, err := a.plugin.client.User.Get(id)
		if err != nil || user == nil {
			a.plugin.client.Log.Warn("Skipping unknown attribute owner", "user_id", id)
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
