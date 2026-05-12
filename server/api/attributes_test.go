// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// TestCreateAttribute_RejectsUnsupportedTypes verifies the
// type allowlist: the plugin only manages text / select /
// multiselect attributes. Anything else (date, user, multiuser)
// must be rejected at the API edge with a 400 before any upstream
// CreatePropertyField call goes out.
func TestCreateAttribute_RejectsUnsupportedTypes(t *testing.T) {
	deps := newFakeDeps(t)
	const callerID = "owner1234567890123456789012"
	_, err := deps.owners.Add(callerID)
	require.NoError(t, err)

	api := New(deps)

	for _, tc := range []struct {
		name string
		typ  string
	}{
		{"date is rejected", "date"},
		{"user is rejected", "user"},
		{"multiuser is rejected", "multiuser"},
		{"garbage type is rejected", "made-up-type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"name": "field-" + tc.typ,
				"type": tc.typ,
			}
			req := asAuthenticated(http.MethodPost, "/api/v1/attributes", callerID, body)
			rec := httptest.NewRecorder()
			api.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code,
				"unsupported type %q must produce 400 (body: %s)", tc.typ, rec.Body.String())
		})
	}

	// And confirm we never reached CreatePropertyField for any of
	// the unsupported requests above.
	deps.api.AssertNotCalled(t, "CreatePropertyField", mock.Anything)
}

// TestCreateAttribute_StripsAdminAttrs is the high-severity H-1
// regression test: an attribute owner POSTing a CPAField with
// admin-only attrs (LDAP/SAML mapping, admin-managed flag, typed
// value semantic, plugin attribution overrides) must NOT see those
// attrs land on the upstream CPA field. We capture the
// PropertyField passed to CreatePropertyField and assert the
// dangerous attrs are stripped while the legitimate ones survive.
func TestCreateAttribute_StripsAdminAttrs(t *testing.T) {
	deps := newFakeDeps(t)

	// Seed: caller is an attribute owner.
	const callerID = "owner1234567890123456789012"
	_, err := deps.owners.Add(callerID)
	require.NoError(t, err)

	// User lookup is needed by some downstream paths but not by
	// create itself; wire a permissive default just in case.
	deps.api.On("GetUser", mock.AnythingOfType("string")).Return(
		&model.User{Id: callerID, Username: "owner", Email: "o@example"},
		(*model.AppError)(nil),
	).Maybe()

	// Capture the field handed to CreatePropertyField so we can
	// assert on its on-the-wire shape.
	var captured *model.PropertyField
	deps.api.On("CreatePropertyField", mock.AnythingOfType("*model.PropertyField")).
		Run(func(args mock.Arguments) {
			captured = args.Get(0).(*model.PropertyField)
		}).
		Return(func(pf *model.PropertyField) *model.PropertyField {
			out := *pf
			out.ID = "field0000000000000000000001"
			return &out
		}, (*model.AppError)(nil))

	api := New(deps)

	// Attempt a malicious create: the body asks for ldap/saml/managed
	// mapping plus tries to claim Protected and SourcePluginID for a
	// fake plugin. None of these may land in the persisted field.
	body := map[string]any{
		"name": "ssn",
		"type": "text",
		"attrs": map[string]any{
			"ldap":             "socialSecurityNumber",
			"saml":             "ssn",
			"managed":          "admin",
			"value_type":       "url",
			"protected":        false,
			"source_plugin_id": "com.attacker.plugin",
			"visibility":       "always", // legitimate, must survive
		},
	}
	req := asAuthenticated(http.MethodPost, "/api/v1/attributes", callerID, body)
	rec := httptest.NewRecorder()

	api.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code, "body: %s", rec.Body.String())
	require.NotNil(t, captured, "CreatePropertyField was not invoked")

	attrs := captured.Attrs
	assert.Empty(t, attrs["ldap"], "LDAP mapping must be stripped (H-1)")
	assert.Empty(t, attrs["saml"], "SAML mapping must be stripped (H-1)")
	assert.Empty(t, attrs["managed"], "Managed flag must be stripped (H-1)")
	assert.Empty(t, attrs["value_type"], "ValueType must be stripped (H-1)")

	// Plugin attribution must be re-asserted regardless of what the
	// caller sent.
	assert.Equal(t, true, attrs["protected"], "Protected attr must be plugin-set")
	assert.Equal(t, deps.pluginID, attrs["source_plugin_id"], "SourcePluginID must be the plugin's own id")

	// Legitimate attrs must survive.
	assert.Equal(t, "always", attrs["visibility"])
}

// TestUpdateAttribute_StripsAdminAttrs is the H-1 PATCH-path
// regression test: an owner cannot inject admin-only attrs through
// a PATCH body either.
func TestUpdateAttribute_StripsAdminAttrs(t *testing.T) {
	deps := newFakeDeps(t)

	const callerID = "owner1234567890123456789012"
	const fieldID = "field0000000000000000000001"
	_, err := deps.owners.Add(callerID)
	require.NoError(t, err)

	require.NoError(t, deps.attrs.Add(store.Record{
		FieldID:     fieldID,
		OwnerUserID: callerID,
	}, nil))

	// Existing field on the upstream side, unprotected so the test
	// can detect the patch round-trip.
	existing := &model.PropertyField{
		ID:      fieldID,
		GroupID: deps.cpaGroupID,
		Name:    "color",
		Type:    model.PropertyFieldTypeText,
		Attrs: model.StringInterface{
			"visibility":       "always",
			"protected":        true,
			"source_plugin_id": deps.pluginID,
		},
	}
	deps.api.On("GetPropertyField", deps.cpaGroupID, fieldID).
		Return(existing, (*model.AppError)(nil))

	var captured *model.PropertyField
	deps.api.On("UpdatePropertyField", deps.cpaGroupID, mock.AnythingOfType("*model.PropertyField")).
		Run(func(args mock.Arguments) {
			captured = args.Get(1).(*model.PropertyField)
		}).
		Return(func(_ string, pf *model.PropertyField) *model.PropertyField { return pf }, (*model.AppError)(nil))

	api := New(deps)

	body := map[string]any{
		"name": "still-color",
		"attrs": map[string]any{
			"ldap":             "evilAttr",
			"saml":             "evilAttr",
			"managed":          "admin",
			"value_type":       "url",
			"protected":        false,
			"source_plugin_id": "com.attacker.plugin",
			"visibility":       "hidden", // legitimate
		},
	}
	req := asAuthenticated(http.MethodPatch, "/api/v1/attributes/"+fieldID, callerID, body)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	require.NotNil(t, captured)

	attrs := captured.Attrs
	assert.Empty(t, attrs["ldap"])
	assert.Empty(t, attrs["saml"])
	assert.Empty(t, attrs["managed"])
	assert.Empty(t, attrs["value_type"])
	assert.Equal(t, true, attrs["protected"])
	assert.Equal(t, deps.pluginID, attrs["source_plugin_id"])
	assert.Equal(t, "hidden", attrs["visibility"])
}

// TestGetAttribute_403ForUnknown covers L-1: requesting a
// non-existent field returns the same 403 as requesting one the
// caller has no access to, so field ids cannot be enumerated.
func TestGetAttribute_403ForUnknown(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	const callerID = "user11111111111111111111111"
	req := asAuthenticated(http.MethodGet, "/api/v1/attributes/zzzzzzzzzzzzzzzzzzzzzzzzzz", callerID, nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// TestResponses_HardeningHeaders covers L-5: every JSON response
// carries `X-Content-Type-Options: nosniff` and `Cache-Control: no-store`
// so misclassified bodies are not executed and intermediaries do not
// cache session-scoped data.
func TestResponses_HardeningHeaders(t *testing.T) {
	deps := newFakeDeps(t)
	api := New(deps)

	req := asAuthenticated(http.MethodGet, "/api/v1/me", "user11111111111111111111111", nil)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
}
