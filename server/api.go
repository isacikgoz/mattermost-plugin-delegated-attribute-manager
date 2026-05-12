// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
)

// ownerView is the JSON payload returned to the System Console UI describing a
// single attribute owner. It intentionally surfaces only the fields needed to
// render a user chip and never leaks anything sensitive.
type ownerView struct {
	UserID    string `json:"user_id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Nickname  string `json:"nickname,omitempty"`
}

// ownersResponse is the body returned by every owners endpoint so the client
// can render the resulting owner list without an extra round trip.
type ownersResponse struct {
	Owners []ownerView `json:"owners"`
}

// ownerRequest captures the body of POST /api/v1/owners.
type ownerRequest struct {
	UserID string `json:"user_id"`
}

// ServeHTTP routes plugin HTTP requests. Only the owners API surface is
// exposed today; additional routes for attribute CRUD and value assignment
// will be layered on top of the same dispatcher.
func (p *Plugin) ServeHTTP(_ *plugin.Context, w http.ResponseWriter, r *http.Request) {
	// Mattermost forwards the calling user via this header. An empty value
	// means the request was not authenticated through the gateway.
	userID := r.Header.Get("Mattermost-User-Id")
	if userID == "" {
		writeJSONError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	if !p.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		writeJSONError(w, http.StatusForbidden, "System admin permission required")
		return
	}

	switch {
	case r.URL.Path == "/api/v1/owners" && r.Method == http.MethodGet:
		p.handleListOwners(w)
	case r.URL.Path == "/api/v1/owners" && r.Method == http.MethodPost:
		p.handleAddOwner(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v1/owners/") && r.Method == http.MethodDelete:
		removeID := strings.TrimPrefix(r.URL.Path, "/api/v1/owners/")
		p.handleRemoveOwner(w, removeID)
	default:
		writeJSONError(w, http.StatusNotFound, "Not found")
	}
}

func (p *Plugin) handleListOwners(w http.ResponseWriter) {
	ids, err := p.ownersStore.list()
	if err != nil {
		p.client.Log.Error("Failed to list attribute owners", "error", err.Error())
		writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute owners")
		return
	}
	writeOwnersResponse(w, p, ids, http.StatusOK)
}

func (p *Plugin) handleAddOwner(w http.ResponseWriter, r *http.Request) {
	var req ownerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid request body")
		return
	}
	if !model.IsValidId(req.UserID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}

	// Validate the user exists before persisting; this keeps the KV store
	// from accumulating stale references to deleted accounts.
	user, err := p.client.User.Get(req.UserID)
	if err != nil || user == nil || user.DeleteAt != 0 {
		writeJSONError(w, http.StatusBadRequest, "User does not exist")
		return
	}

	ids, err := p.ownersStore.add(req.UserID)
	if err != nil {
		p.client.Log.Error("Failed to add attribute owner", "error", err.Error(), "user_id", req.UserID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to add attribute owner")
		return
	}
	writeOwnersResponse(w, p, ids, http.StatusOK)
}

func (p *Plugin) handleRemoveOwner(w http.ResponseWriter, userID string) {
	if !model.IsValidId(userID) {
		writeJSONError(w, http.StatusBadRequest, "Invalid user_id")
		return
	}
	ids, err := p.ownersStore.remove(userID)
	if err != nil {
		p.client.Log.Error("Failed to remove attribute owner", "error", err.Error(), "user_id", userID)
		writeJSONError(w, http.StatusInternalServerError, "Failed to remove attribute owner")
		return
	}
	writeOwnersResponse(w, p, ids, http.StatusOK)
}

// writeOwnersResponse hydrates owner IDs with user details. Owner IDs whose
// user account no longer exists are silently skipped so the UI never renders
// orphaned chips.
func writeOwnersResponse(w http.ResponseWriter, p *Plugin, ids []string, status int) {
	views := make([]ownerView, 0, len(ids))
	for _, id := range ids {
		user, err := p.client.User.Get(id)
		if err != nil || user == nil {
			p.client.Log.Warn("Skipping unknown attribute owner", "user_id", id)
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

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
