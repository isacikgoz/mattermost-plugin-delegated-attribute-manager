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

// Plugin websocket events. The webapp prepends `custom_<pluginid>_`
// before subscribing, so these constants stay short and free of dots.
const (
	wsEventOwnerStatusChanged = "owner_status_changed"
	wsEventAccessChanged      = "access_changed"
	wsEventAttributesChanged  = "attributes_changed"
)

// ServeHTTP is the single entry point for every plugin REST request and
// dispatches to handlers based on path + method. Authentication
// (Mattermost-User-Id) is enforced for every route; per-route
// authorization (admin vs. owner vs. delegate) lives next to the
// handlers themselves.
func (p *Plugin) ServeHTTP(_ *plugin.Context, w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("Mattermost-User-Id")
	if userID == "" {
		writeJSONError(w, http.StatusUnauthorized, "Not authenticated")
		return
	}

	switch {
	// Self status — every authenticated user.
	case r.URL.Path == "/api/v1/me" && r.Method == http.MethodGet:
		p.handleGetMe(w, userID)
	case r.URL.Path == "/api/v1/owners/me" && r.Method == http.MethodGet:
		p.handleGetMe(w, userID)

	// Owners — system admin only.
	case r.URL.Path == "/api/v1/owners" && r.Method == http.MethodGet:
		p.adminOnly(userID, w, p.handleListOwners)
	case r.URL.Path == "/api/v1/owners" && r.Method == http.MethodPost:
		p.adminOnly(userID, w, func(w http.ResponseWriter) { p.handleAddOwner(w, r) })
	case strings.HasPrefix(r.URL.Path, "/api/v1/owners/") && r.Method == http.MethodDelete:
		ownerID := strings.TrimPrefix(r.URL.Path, "/api/v1/owners/")
		p.adminOnly(userID, w, func(w http.ResponseWriter) { p.handleRemoveOwner(w, ownerID) })

	// Attribute CRUD + delegates.
	case r.URL.Path == "/api/v1/attributes" && r.Method == http.MethodGet:
		p.handleListAttributes(w, userID)
	case r.URL.Path == "/api/v1/attributes" && r.Method == http.MethodPost:
		p.handleCreateAttribute(w, r, userID)
	case strings.HasPrefix(r.URL.Path, "/api/v1/attributes/"):
		p.routeAttributePath(w, r, userID)

	// User CPA values.
	case strings.HasPrefix(r.URL.Path, "/api/v1/users/") && strings.HasSuffix(r.URL.Path, "/values"):
		targetUserID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/users/"), "/values")
		switch r.Method {
		case http.MethodGet:
			p.handleGetUserValues(w, userID, targetUserID)
		case http.MethodPatch, http.MethodPut:
			p.handleSetUserValues(w, r, userID, targetUserID)
		default:
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}

	default:
		writeJSONError(w, http.StatusNotFound, "Not found")
	}
}

// routeAttributePath disambiguates the suffix variants of
// /api/v1/attributes/{id}[/delegates[/{userID}]].
func (p *Plugin) routeAttributePath(w http.ResponseWriter, r *http.Request, callerID string) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/attributes/")
	parts := strings.Split(rest, "/")

	switch len(parts) {
	case 1:
		fieldID := parts[0]
		switch r.Method {
		case http.MethodGet:
			p.handleGetAttribute(w, callerID, fieldID)
		case http.MethodPatch, http.MethodPut:
			p.handleUpdateAttribute(w, r, callerID, fieldID)
		case http.MethodDelete:
			p.handleDeleteAttribute(w, callerID, fieldID)
		default:
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
	case 2:
		fieldID, sub := parts[0], parts[1]
		if sub != "delegates" {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			p.handleListDelegates(w, callerID, fieldID)
		case http.MethodPost:
			p.handleAddDelegate(w, r, callerID, fieldID)
		default:
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
		}
	case 3:
		fieldID, sub, delegateID := parts[0], parts[1], parts[2]
		if sub != "delegates" {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		if r.Method != http.MethodDelete {
			writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
			return
		}
		p.handleRemoveDelegate(w, callerID, fieldID, delegateID)
	default:
		writeJSONError(w, http.StatusNotFound, "Not found")
	}
}

// adminOnly is a tiny gate that 403s non-admins before invoking the
// supplied handler.
func (p *Plugin) adminOnly(userID string, w http.ResponseWriter, fn func(http.ResponseWriter)) {
	if !p.client.User.HasPermissionTo(userID, model.PermissionManageSystem) {
		writeJSONError(w, http.StatusForbidden, "System admin permission required")
		return
	}
	fn(w)
}

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
