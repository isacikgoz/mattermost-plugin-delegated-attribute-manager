// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"runtime/debug"

	"github.com/gorilla/mux"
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

// API is a thin wrapper around a gorilla/mux router that exposes the
// plugin's REST surface. Handlers live alongside this file in
// `api_*.go`; this file is only responsible for routing, request
// authentication/authorization middleware, and shared response helpers.
//
// The structure intentionally mirrors mattermost-server's
// `channels/api4` package: a single `routes()` setup method, subrouters
// scoped by URL prefix, and middleware applied via `router.Use()`.
type API struct {
	plugin *Plugin
	router *mux.Router
}

// newAPI builds the router tree once at activation time. The plugin's
// `ServeHTTP` then delegates every request to `api.router`.
func newAPI(p *Plugin) *API {
	a := &API{plugin: p}
	a.router = mux.NewRouter()
	a.router.NotFoundHandler = http.HandlerFunc(notFoundHandler)
	a.router.MethodNotAllowedHandler = http.HandlerFunc(methodNotAllowedHandler)

	a.routes()
	return a
}

// ServeHTTP makes API itself satisfy http.Handler so callers can
// dispatch directly without reaching into router internals.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.router.ServeHTTP(w, r)
}

// routes wires every URL the plugin understands. URL parameter regexes
// follow mattermost-server's conventions:
//   - user/field IDs: `[A-Za-z0-9]+` (matches `model.IsValidId`)
//   - method gating happens via .Methods(...) on each route
func (a *API) routes() {
	// Every plugin request must be authenticated by Mattermost; the
	// gateway sets `Mattermost-User-Id` on success. recoverPanic
	// guarantees we never leak a panic to the gateway as a 502.
	a.router.Use(a.recoverPanic, a.requireSession)

	v1 := a.router.PathPrefix("/api/v1").Subrouter()

	// Self-status -- every authenticated user.
	v1.HandleFunc("/me", a.handleGetMe).Methods(http.MethodGet)
	// Legacy alias kept so older webapp builds still work; new code
	// should call `/api/v1/me`. Registered before /owners/{id} so the
	// literal path wins over the regex variant.
	v1.HandleFunc("/owners/me", a.handleGetMe).Methods(http.MethodGet)

	// Owners management -- system admin only.
	owners := v1.PathPrefix("/owners").Subrouter()
	owners.Use(a.requireSystemAdmin)
	owners.HandleFunc("", a.handleListOwners).Methods(http.MethodGet)
	owners.HandleFunc("", a.handleAddOwner).Methods(http.MethodPost)
	owners.HandleFunc("/{user_id:[A-Za-z0-9]+}", a.handleRemoveOwner).Methods(http.MethodDelete)

	// Attributes -- creation requires "owner" status (enforced inside
	// the handler since that authorization depends on KV state, not
	// the request URL). Listing returns only the caller's accessible
	// attributes.
	attrs := v1.PathPrefix("/attributes").Subrouter()
	attrs.HandleFunc("", a.handleListAttributes).Methods(http.MethodGet)
	attrs.HandleFunc("", a.handleCreateAttribute).Methods(http.MethodPost)

	// Single-attribute routes: GET allows owner OR delegate; mutating
	// methods require the caller to be the field owner. We attach
	// `ownerOnly` only to the routes that need it so GET stays open
	// for delegates.
	attrs.HandleFunc("/{field_id:[A-Za-z0-9]+}", a.handleGetAttribute).Methods(http.MethodGet)
	attrs.HandleFunc("/{field_id:[A-Za-z0-9]+}", a.ownerOnly(a.handleUpdateAttribute)).Methods(http.MethodPatch, http.MethodPut)
	attrs.HandleFunc("/{field_id:[A-Za-z0-9]+}", a.ownerOnly(a.handleDeleteAttribute)).Methods(http.MethodDelete)

	// Delegate management is owner-only across the board.
	delegates := attrs.PathPrefix("/{field_id:[A-Za-z0-9]+}/delegates").Subrouter()
	delegates.Use(a.requireFieldOwner)
	delegates.HandleFunc("", a.handleListDelegates).Methods(http.MethodGet)
	delegates.HandleFunc("", a.handleAddDelegate).Methods(http.MethodPost)
	delegates.HandleFunc("/{user_id:[A-Za-z0-9]+}", a.handleRemoveDelegate).Methods(http.MethodDelete)

	// CPA values for a target user. The handlers themselves filter to
	// attributes the caller can manage.
	values := v1.PathPrefix("/users/{user_id:[A-Za-z0-9]+}/values").Subrouter()
	values.HandleFunc("", a.handleGetUserValues).Methods(http.MethodGet)
	values.HandleFunc("", a.handleSetUserValues).Methods(http.MethodPatch, http.MethodPut)
}

// ----------------------------------------------------------------------------
// Middleware
// ----------------------------------------------------------------------------

// recoverPanic turns any panic in a handler into a clean 500 + log
// instead of letting it bubble up to the plugin gateway, which would
// otherwise reset the connection and leave the webapp guessing.
func (a *API) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.plugin.client.Log.Error("Recovered from panic in API handler",
					"path", r.URL.Path, "method", r.Method,
					"panic", rec, "stack", string(debug.Stack()))
				writeJSONError(w, http.StatusInternalServerError, "Internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requireSession enforces that Mattermost has authenticated the user;
// the gateway communicates this via the `Mattermost-User-Id` header.
// On success the caller's user id is stashed in the request context so
// downstream handlers and middleware can look it up without re-reading
// the header.
func (a *API) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := r.Header.Get("Mattermost-User-Id")
		if userID == "" {
			writeJSONError(w, http.StatusUnauthorized, "Not authenticated")
			return
		}
		next.ServeHTTP(w, r.WithContext(withCallerID(r.Context(), userID)))
	})
}

// requireSystemAdmin gates a subrouter on the system admin role. Used
// for owner-management endpoints.
func (a *API) requireSystemAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := callerIDFromContext(r.Context())
		if !a.plugin.client.User.HasPermissionTo(callerID, model.PermissionManageSystem) {
			writeJSONError(w, http.StatusForbidden, "System admin permission required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireFieldOwner loads the attribute record matched by the
// `{field_id}` URL parameter and rejects callers that aren't the
// recorded owner. The loaded record is attached to the context so
// handlers don't have to re-fetch it.
func (a *API) requireFieldOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := callerIDFromContext(r.Context())
		fieldID := mux.Vars(r)["field_id"]

		rec, ok, err := a.plugin.attributesStore.get(fieldID)
		if err != nil {
			a.plugin.client.Log.Error("Failed to read attribute record",
				"field_id", fieldID, "error", err.Error())
			writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
			return
		}
		if !ok {
			writeJSONError(w, http.StatusNotFound, "Attribute not found")
			return
		}
		if !a.plugin.callerIsOwnerOf(callerID, rec) {
			writeJSONError(w, http.StatusForbidden, "Only the attribute owner can perform this action")
			return
		}

		next.ServeHTTP(w, r.WithContext(withAttributeRecord(r.Context(), rec)))
	})
}

// ownerOnly is the per-route flavor of requireFieldOwner. We use it on
// the single-attribute PATCH/DELETE routes because GET on the same URL
// must remain accessible to delegates -- attaching this as subrouter
// middleware would block GET too.
func (a *API) ownerOnly(handler http.HandlerFunc) http.HandlerFunc {
	return a.requireFieldOwner(handler).ServeHTTP
}

// ----------------------------------------------------------------------------
// Context helpers
// ----------------------------------------------------------------------------

type contextKey string

const (
	ctxKeyCallerID        contextKey = "caller_id"
	ctxKeyAttributeRecord contextKey = "attribute_record"
)

func withCallerID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyCallerID, id)
}

func callerIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyCallerID).(string)
	return id
}

func withAttributeRecord(ctx context.Context, rec attributeRecord) context.Context {
	return context.WithValue(ctx, ctxKeyAttributeRecord, rec)
}

// attributeRecordFromContext returns the record loaded by
// `requireFieldOwner` (or its alias `ownerOnly`). The boolean is false
// when the route did not pass through the owner middleware.
func attributeRecordFromContext(ctx context.Context) (attributeRecord, bool) {
	rec, ok := ctx.Value(ctxKeyAttributeRecord).(attributeRecord)
	return rec, ok
}

// ----------------------------------------------------------------------------
// Plugin entry point
// ----------------------------------------------------------------------------

// ServeHTTP is the plugin gateway entry point and simply forwards to
// the API router built at activation time.
func (p *Plugin) ServeHTTP(_ *plugin.Context, w http.ResponseWriter, r *http.Request) {
	if p.api == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "Plugin is not ready")
		return
	}
	p.api.ServeHTTP(w, r)
}

// ----------------------------------------------------------------------------
// Shared HTTP helpers
// ----------------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func notFoundHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusNotFound, "Not found")
}

func methodNotAllowedHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
