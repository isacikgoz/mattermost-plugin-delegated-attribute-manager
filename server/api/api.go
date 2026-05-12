// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"

	"github.com/gorilla/mux"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// URL parameter names. Centralized so the routing table and handlers
// agree on the canonical keys (typos in `mux.Vars(r)["..."]` are
// otherwise silent zero-value bugs).
const (
	pathParamFieldID = "field_id"
	pathParamUserID  = "user_id"
)

// idPattern is the path-parameter regex shared by every Mattermost-id
// route param. Matches the `model.IsValidId` charset.
const idPattern = "[A-Za-z0-9]+"

// API is the plugin's REST surface. The router, middleware, and
// handlers all hang off this struct; the only externally-visible
// entry point is `ServeHTTP`. Lifetime: built once at activation
// time and reused for every request.
type API struct {
	deps    Deps
	router  *mux.Router
	audit   *Auditor
	limiter *RateLimiter
}

// New returns an API ready to serve requests. The router is built
// eagerly so route-table errors surface at activation rather than
// per-request.
func New(deps Deps) *API {
	a := &API{
		deps:    deps,
		audit:   NewAuditor(deps.LogAuditRec),
		limiter: NewRateLimiter(),
	}

	a.router = mux.NewRouter()
	a.router.NotFoundHandler = http.HandlerFunc(notFoundHandler)
	a.router.MethodNotAllowedHandler = http.HandlerFunc(methodNotAllowedHandler)
	a.routes()
	return a
}

// ServeHTTP forwards to the internal router. Lets the API satisfy
// http.Handler so callers don't have to reach into router internals.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.router.ServeHTTP(w, r)
}

// routes wires every URL the plugin understands. Conventions match
// mattermost-server's `channels/api4` package:
//   - id-shaped path params use the [idPattern] regex
//   - method gating happens via .Methods() on each route
//   - middleware that applies to a whole subtree is attached via
//     subrouter.Use(); per-route middleware uses helpers like
//     [API.ownerOnly]
func (a *API) routes() {
	// Order matters here. recoverPanic must be outermost so panics
	// in any subsequent middleware are still caught. limitBody comes
	// second so JSON decoders downstream get the bounded reader.
	// requireSession is the auth gate; rateLimit needs the caller id
	// it stashes, hence the ordering.
	a.router.Use(a.recoverPanic, a.limitBody, a.requireSession, a.rateLimit)

	fieldPath := "/{" + pathParamFieldID + ":" + idPattern + "}"
	userPath := "/{" + pathParamUserID + ":" + idPattern + "}"

	v1 := a.router.PathPrefix("/api/v1").Subrouter()

	// Self-status for any authenticated user. The legacy
	// `/owners/me` alias is registered before the owners subrouter
	// so the literal path wins over the regex variant.
	v1.HandleFunc("/me", a.handleGetMe).Methods(http.MethodGet)
	v1.HandleFunc("/owners/me", a.handleGetMe).Methods(http.MethodGet)

	owners := v1.PathPrefix("/owners").Subrouter()
	owners.Use(a.requireSystemAdmin)
	owners.HandleFunc("", a.handleListOwners).Methods(http.MethodGet)
	owners.HandleFunc("", a.handleAddOwner).Methods(http.MethodPost)
	owners.HandleFunc(userPath, a.handleRemoveOwner).Methods(http.MethodDelete)

	attrs := v1.PathPrefix("/attributes").Subrouter()
	attrs.HandleFunc("", a.handleListAttributes).Methods(http.MethodGet)
	attrs.HandleFunc("", a.handleCreateAttribute).Methods(http.MethodPost)

	// GET on a single attribute is delegate-readable; PATCH / DELETE
	// are owner-only. We attach `ownerOnly` per-route so GET stays
	// open to delegates.
	attrs.HandleFunc(fieldPath, a.handleGetAttribute).Methods(http.MethodGet)
	attrs.HandleFunc(fieldPath, a.ownerOnly(a.handleUpdateAttribute)).Methods(http.MethodPatch, http.MethodPut)
	attrs.HandleFunc(fieldPath, a.ownerOnly(a.handleDeleteAttribute)).Methods(http.MethodDelete)

	// Delegate management is owner-only across the board, so the
	// middleware sits on the subrouter.
	delegates := attrs.PathPrefix(fieldPath + "/delegates").Subrouter()
	delegates.Use(a.requireFieldOwner)
	delegates.HandleFunc("", a.handleListDelegates).Methods(http.MethodGet)
	delegates.HandleFunc("", a.handleAddDelegate).Methods(http.MethodPost)
	delegates.HandleFunc(userPath, a.handleRemoveDelegate).Methods(http.MethodDelete)

	values := v1.PathPrefix("/users" + userPath + "/values").Subrouter()
	values.HandleFunc("", a.handleGetUserValues).Methods(http.MethodGet)
	values.HandleFunc("", a.handleSetUserValues).Methods(http.MethodPatch, http.MethodPut)
}

// callerIsOwnerOf is the strict authorization check used by mutating
// endpoints: the caller must be the recorded owner AND still be in
// the global attribute owners list. Fails closed (returns false) on
// any KV error.
func (a *API) callerIsOwnerOf(callerID string, rec store.Record) bool {
	if rec.OwnerUserID != callerID {
		return false
	}
	isOwner, err := a.deps.OwnersStore().Contains(callerID)
	if err != nil {
		a.deps.Client().Log.Error("Failed to verify owner status", "error", err.Error())
		return false
	}
	return isOwner
}
