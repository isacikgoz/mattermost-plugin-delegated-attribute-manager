// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/mattermost/mattermost/server/public/model"
)

// writeJSON serializes payload, sets a small set of always-on
// hardening headers, and writes the response. Hardening headers:
//
//   - Content-Type: application/json -- correct mime
//   - X-Content-Type-Options: nosniff -- block mime sniffing on
//     browsers that would otherwise execute a misclassified body
//   - Cache-Control: no-store / Pragma: no-cache -- session-scoped
//     plugin data should never be cached by intermediaries
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeJSONError emits the standard `{"error":"..."}` body.
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func notFoundHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusNotFound, "Not found")
}

func methodNotAllowedHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
}

// rejectClient bundles the audit-fail + JSON error reply for a 4xx
// response. Use it for client errors (validation failures, missing
// user ids, permission denies) where the failure is the caller's
// fault and does not warrant a server-log entry. Both the audit
// record and the JSON body are stamped with the same status.
func rejectClient(w http.ResponseWriter, rec *model.AuditRecord, status int, publicMsg string, err error) {
	failAudit(rec, status, err)
	writeJSONError(w, status, publicMsg)
}

// serverError bundles the audit-fail + server-log + JSON 500 reply
// for an internal failure. publicMsg goes to the client; err is
// recorded in the audit and in the operational log along with any
// extra logKV pairs.
func (a *API) serverError(w http.ResponseWriter, rec *model.AuditRecord, publicMsg string, err error, logKV ...any) {
	const status = http.StatusInternalServerError
	failAudit(rec, status, err)
	if err != nil {
		kv := append([]any{"error", err.Error()}, logKV...)
		a.deps.Client().Log.Error(publicMsg, kv...)
	}
	writeJSONError(w, status, publicMsg)
}

// decodeStrictJSON decodes one JSON document from body into out and
// rejects unknown fields. We use it on plugin-defined request DTOs
// (`ownerRequest`, `addDelegateRequest`) for defense-in-depth: an
// owner cannot slip in attrs the plugin does not model, and clients
// catch typos at the edge.
//
// Mattermost upstream types like `model.CPAField` and
// `model.PropertyFieldPatch` are decoded with the standard decoder
// because we want forward-compatibility with future server-side
// fields; admin-only attrs are stripped post-decode by the cpa
// package instead.
func decodeStrictJSON(body io.Reader, out any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	return dec.Decode(out)
}
