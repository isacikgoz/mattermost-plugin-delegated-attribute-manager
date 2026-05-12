// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package cpa

import (
	"testing"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSanitizeOwnerSubmission_StripsAdminAttrs covers H-1: an attribute
// owner submitting a CPA field must not be able to configure LDAP/SAML
// mappings, mark a field as admin-managed, claim a typed value
// semantic, or assert plugin protection ownership themselves.
func TestSanitizeOwnerSubmission_StripsAdminAttrs(t *testing.T) {
	field := &model.CPAField{
		PropertyField: model.PropertyField{
			Name: "ssn",
			Type: model.PropertyFieldTypeText,
		},
		Attrs: model.CPAAttrs{
			LDAP:           "socialSecurityNumber",
			SAML:           "ssn",
			Managed:        "admin",
			ValueType:      "url",
			Protected:      false,
			SourcePluginID: "com.attacker.plugin",
		},
	}

	SanitizeOwnerSubmission(field)

	assert.Empty(t, field.Attrs.LDAP, "LDAP mapping must be stripped")
	assert.Empty(t, field.Attrs.SAML, "SAML mapping must be stripped")
	assert.Empty(t, field.Attrs.Managed, "Managed flag must be stripped")
	assert.Empty(t, field.Attrs.ValueType, "ValueType must be stripped")

	// SanitizeOwnerSubmission only zeroes the admin-only attrs; the
	// caller is expected to set Protected / SourcePluginID to the
	// plugin's own values *after* this. Verify those fields are
	// untouched here so the contract is explicit.
	assert.False(t, field.Attrs.Protected)
	assert.Equal(t, "com.attacker.plugin", field.Attrs.SourcePluginID)
}

// TestSanitizeOwnerPatch_StripsAdminAttrs covers H-1 on the PATCH path.
// `PropertyFieldPatch.Attrs` is a free-form map that wholesale replaces
// the persisted attrs blob, so any admin-only key the owner sends must
// be removed before the patch is applied.
func TestSanitizeOwnerPatch_StripsAdminAttrs(t *testing.T) {
	patch := &model.PropertyFieldPatch{
		Attrs: &model.StringInterface{
			"ldap":             "secretAttribute",
			"saml":             "secretAttribute",
			"managed":          "admin",
			"value_type":       "phone",
			"protected":        false,
			"source_plugin_id": "com.attacker.plugin",
			"visibility":       "always", // legitimate, must survive
			"sort_order":       float64(5),
		},
	}

	SanitizeOwnerPatch(patch)

	for _, key := range adminOnlyAttrs {
		_, present := (*patch.Attrs)[key]
		assert.False(t, present, "key %q must be stripped from owner patch", key)
	}

	// Legitimate owner-controlled attrs must survive.
	assert.Equal(t, "always", (*patch.Attrs)["visibility"])
	assert.EqualValues(t, 5, (*patch.Attrs)["sort_order"])
}

// TestSanitizeOwnerPatch_NilSafe protects against nil dereference when
// the patch carries no attrs payload (typical name-only renames).
func TestSanitizeOwnerPatch_NilSafe(t *testing.T) {
	require.NotPanics(t, func() {
		SanitizeOwnerPatch(nil)
	})
	require.NotPanics(t, func() {
		SanitizeOwnerPatch(&model.PropertyFieldPatch{})
	})
}

// TestToRPCSafePropertyField_FlattensOptions verifies the gob-safety
// transform: option slices come out as plain []any / map[string]any
// instead of the generic typed slice that the plugin RPC layer cannot
// serialize.
func TestToRPCSafePropertyField_FlattensOptions(t *testing.T) {
	field := &model.CPAField{
		PropertyField: model.PropertyField{
			Name: "color",
			Type: model.PropertyFieldTypeMultiselect,
		},
		Attrs: model.CPAAttrs{
			Visibility: model.CustomProfileAttributesVisibilityAlways,
			Options: model.PropertyOptions[*model.CustomProfileAttributesSelectOption]{
				{ID: "id-red", Name: "Red"},
				{ID: "id-blue", Name: "Blue"},
			},
		},
	}

	pf, err := ToRPCSafePropertyField(field)
	require.NoError(t, err)
	require.NotNil(t, pf.Attrs)

	options, ok := pf.Attrs["options"].([]any)
	require.True(t, ok, "options should flatten to []any, got %T", pf.Attrs["options"])
	require.Len(t, options, 2)

	for i, opt := range options {
		entry, ok := opt.(map[string]any)
		require.True(t, ok, "option[%d] should flatten to map[string]any, got %T", i, opt)
		assert.NotEmpty(t, entry["id"])
		assert.NotEmpty(t, entry["name"])
	}
}
