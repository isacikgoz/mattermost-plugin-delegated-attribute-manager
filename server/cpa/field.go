// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Package cpa contains helpers that adapt Mattermost's canonical
// Custom Profile Attribute types to this plugin's safety model.
//
// Mattermost's `model.CPAField` mixes user-presentation attrs (name,
// type, options, ...) with admin-only attrs (LDAP/SAML mapping,
// admin-managed flags). This plugin lets non-admin "attribute owners"
// edit the user-presentation attrs but must hold the admin-only ones
// constant -- otherwise an owner could, for example, configure an
// LDAP mapping that exfiltrates sensitive directory data they do not
// have permission to read.
//
// `SanitizeOwnerSubmission` and `SanitizeOwnerPatch` are the central
// chokepoints that strip those attrs from any payload an owner sends.
// `ToRPCSafePropertyField` flattens the canonical typed options slice
// into plain Go values that the plugin RPC layer (encoding/gob) can
// serialize.
package cpa

import (
	"encoding/json"
	"fmt"

	"github.com/mattermost/mattermost/server/public/model"
)

// adminOnlyAttrs is the set of CPAField attrs an attribute owner is
// not allowed to set. They map directly to Mattermost-server admin
// capabilities (configuring LDAP/SAML sync, marking a field as
// admin-managed, declaring a typed value semantic, or claiming
// plugin-protection ownership) and must never be derived from owner
// input -- only the System Console (system admin role) may set them
// via the upstream API. Plugin-set values for `protected` and
// `source_plugin_id` are re-applied separately after sanitization.
var adminOnlyAttrs = []string{
	model.CustomProfileAttributesPropertyAttrsLDAP,
	model.CustomProfileAttributesPropertyAttrsSAML,
	model.CustomProfileAttributesPropertyAttrsManaged,
	model.CustomProfileAttributesPropertyAttrsValueType,
	model.PropertyAttrsProtected,
	model.PropertyAttrsSourcePluginID,
}

// supportedFieldTypes is the allowlist of Mattermost CPA field types
// the plugin is willing to manage. Mattermost supports more types
// (date, user, multiuser) but we deliberately do not expose them:
//
//   - `date` lacks a clean owner-edit story without timezone UX work
//   - `user` / `multiuser` would let an owner reference users they
//     might not have visibility on, and their value type carries
//     userIds that need additional permission gating to display
//
// Add to this set only after thinking through the value-editor and
// permission implications for the new type.
var supportedFieldTypes = map[model.PropertyFieldType]struct{}{
	model.PropertyFieldTypeText:        {},
	model.PropertyFieldTypeSelect:      {},
	model.PropertyFieldTypeMultiselect: {},
}

// IsSupportedFieldType reports whether the plugin is willing to
// create or update a field of the given type. Unsupported types are
// rejected at the API edge with a 400.
func IsSupportedFieldType(t model.PropertyFieldType) bool {
	_, ok := supportedFieldTypes[t]
	return ok
}

// SanitizeOwnerSubmission removes admin-only attrs from a CPAField
// decoded directly from a request body. Apply this before any other
// validation (`SanitizeAndValidate`, access-mode validation, ...) so
// downstream code sees a payload that obeys the plugin's authorization
// boundary.
func SanitizeOwnerSubmission(field *model.CPAField) {
	field.Attrs.LDAP = ""
	field.Attrs.SAML = ""
	field.Attrs.Managed = ""
	field.Attrs.ValueType = ""
}

// SanitizeOwnerPatch removes admin-only attrs from a PropertyFieldPatch
// before it is applied to an existing field. The patch's `Attrs` is a
// free-form map (Mattermost replaces the whole attrs blob on apply),
// so anything we do not strip here will land in the persisted field.
func SanitizeOwnerPatch(patch *model.PropertyFieldPatch) {
	if patch == nil || patch.Attrs == nil {
		return
	}
	for _, key := range adminOnlyAttrs {
		delete(*patch.Attrs, key)
	}
}

// ToRPCSafePropertyField converts a CPAField into a PropertyField
// whose `Attrs` map only holds gob-encodable values. The canonical
// `CPAField.ToPropertyField` puts a typed
// `model.PropertyOptions[*CustomProfileAttributesSelectOption]` slice
// directly into `attrs["options"]`; the plugin RPC layer (encoding/gob)
// has no registration for that generic instantiation and refuses to
// serialize it. JSON-roundtripping the attrs flattens every value
// into plain []any / map[string]any / scalar types.
func ToRPCSafePropertyField(field *model.CPAField) (*model.PropertyField, error) {
	pf := field.ToPropertyField()
	raw, err := json.Marshal(pf.Attrs)
	if err != nil {
		return nil, fmt.Errorf("marshal CPA field attrs: %w", err)
	}
	var attrs model.StringInterface
	if err := json.Unmarshal(raw, &attrs); err != nil {
		return nil, fmt.Errorf("unmarshal CPA field attrs: %w", err)
	}
	pf.Attrs = attrs
	return pf, nil
}
