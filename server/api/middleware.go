// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"
	"runtime/debug"

	"github.com/gorilla/mux"
	"github.com/mattermost/mattermost/server/public/model"
)

// maxBodyBytes caps every request body to 1 MiB. This is well above
// the size of any legitimate payload the plugin accepts (a CPA field
// definition with a few dozen options) but keeps a malicious caller
// from exhausting plugin process memory by streaming a multi-GB body
// into json.Decoder. Returns 413 Request Entity Too Large on overflow
// (the standard MaxBytesReader behavior).
const maxBodyBytes = 1 << 20

// recoverPanic turns any panic inside a handler into a clean 500 + log
// instead of letting it bubble up to the plugin gateway, which would
// otherwise reset the gRPC connection and leave subsequent requests
// failing with "connection is shut down".
func (a *API) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.deps.Client().Log.Error("Recovered from panic in API handler",
					"path", r.URL.Path, "method", r.Method,
					"panic", rec, "stack", string(debug.Stack()))
				writeJSONError(w, http.StatusInternalServerError, "Internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// limitBody wraps the request body in `http.MaxBytesReader`. The cap
// applies to every endpoint regardless of method (GET requests
// typically have no body, but the wrap is cheap and removes a class
// of "what if someone POSTs to a GET route" surprises).
func (a *API) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// requireSession enforces that the request was authenticated by the
// Mattermost gateway, which signals success by setting the
// `Mattermost-User-Id` request header. The user id is stashed in the
// request context so downstream middleware and handlers can look it
// up without re-reading the header.
//
// In standard Mattermost deployments the plugin process is not
// reachable except via the gateway, so the header value is
// trustworthy. Operators reverse-proxying directly to the plugin
// process MUST strip this header at the proxy.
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

// rateLimit applies the per-user token bucket. Anonymous calls (no
// caller id) are allowed through without limiting because the
// `requireSession` middleware ahead of us would have rejected them
// already; the early-return is defensive.
func (a *API) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := callerIDFromContext(r.Context())
		if callerID == "" {
			next.ServeHTTP(w, r)
			return
		}
		if !a.limiter.Allow(callerID) {
			writeJSONError(w, http.StatusTooManyRequests, "Rate limit exceeded; please slow down")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireSystemAdmin gates a subrouter on the system admin role.
// Used for owner-management endpoints.
func (a *API) requireSystemAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := callerIDFromContext(r.Context())
		if !a.deps.Client().User.HasPermissionTo(callerID, model.PermissionManageSystem) {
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
//
// "field does not exist" and "you are not the owner" both return
// 403 (rather than 404 for the former) so callers cannot enumerate
// the field-id space through differential responses.
func (a *API) requireFieldOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callerID := callerIDFromContext(r.Context())
		fieldID := mux.Vars(r)[pathParamFieldID]

		rec, ok, err := a.deps.AttributesStore().Get(fieldID)
		if err != nil {
			a.deps.Client().Log.Error("Failed to read attribute record",
				"field_id", fieldID, "error", err.Error())
			writeJSONError(w, http.StatusInternalServerError, "Failed to read attribute")
			return
		}
		if !ok || !a.callerIsOwnerOf(callerID, rec) {
			writeJSONError(w, http.StatusForbidden, "Attribute not found or not accessible")
			return
		}

		next.ServeHTTP(w, r.WithContext(withAttributeRecord(r.Context(), rec)))
	})
}

// ownerOnly is the per-route flavor of `requireFieldOwner`. Use it on
// single-attribute routes that share a path with non-owner methods
// (e.g., GET on `/attributes/{id}` is delegate-readable, PATCH /
// DELETE on the same path is owner-only) -- attaching the middleware
// to the whole subrouter would gate the GET too.
func (a *API) ownerOnly(handler http.HandlerFunc) http.HandlerFunc {
	return a.requireFieldOwner(handler).ServeHTTP
}
