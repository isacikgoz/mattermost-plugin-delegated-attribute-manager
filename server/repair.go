// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"fmt"

	"github.com/mattermost/mattermost/server/public/model"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/cpa"
)

// repairAttributeProtection walks every CPA field tracked in the
// plugin KV store and ensures it carries `attrs.protected = true` and
// `attrs.source_plugin_id = manifest.Id`. This makes the plugin
// self-healing for fields that were created before protection was
// enforced (or had it stripped through some other path) so the
// System Console cannot mutate them after the next activation.
//
// Failure modes -- all logged-only, never propagated:
//   - field went missing upstream  (someone deleted it directly)
//   - field is owned by another plugin  (we will not steal it)
//   - validation fails after re-stamping  (logged; left alone)
//   - update RPC fails  (transient; retried on next activation)
func (p *Plugin) repairAttributeProtection() error {
	records, err := p.attributesStore.ListAll()
	if err != nil {
		return fmt.Errorf("list attribute records: %w", err)
	}

	var firstErr error
	for _, rec := range records {
		field, err := p.client.Property.GetPropertyField(p.cpaGroupID, rec.FieldID)
		if err = safeAppErr(err); err != nil {
			p.client.Log.Warn("Skipping protection repair for missing field",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		cpaField, err := model.NewCPAFieldFromPropertyField(field)
		if err != nil {
			p.client.Log.Warn("Skipping protection repair for unparseable field",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		if cpaField.Attrs.Protected && cpaField.Attrs.SourcePluginID == manifest.Id {
			continue // already in the desired state
		}

		// Hands off if some other plugin already claimed this field.
		// Surface it so an operator can clean up.
		if cpaField.Attrs.SourcePluginID != "" && cpaField.Attrs.SourcePluginID != manifest.Id {
			p.client.Log.Warn("Refusing to repair attribute owned by another plugin",
				"field_id", rec.FieldID,
				"source_plugin_id", cpaField.Attrs.SourcePluginID)
			continue
		}

		cpaField.Attrs.Protected = true
		cpaField.Attrs.SourcePluginID = manifest.Id

		if appErr := cpaField.SanitizeAndValidate(); appErr != nil {
			p.client.Log.Warn("Skipping protection repair after validation failure",
				"field_id", rec.FieldID, "error", appErr.Error())
			continue
		}

		pf, err := cpa.ToRPCSafePropertyField(cpaField)
		if err != nil {
			p.client.Log.Warn("Failed to encode attribute for repair",
				"field_id", rec.FieldID, "error", err.Error())
			continue
		}

		_, updErr := p.client.Property.UpdatePropertyField(p.cpaGroupID, pf)
		if updErr = safeAppErr(updErr); updErr != nil {
			p.client.Log.Warn("Failed to repair attribute protection",
				"field_id", rec.FieldID, "error", updErr.Error())
			if firstErr == nil {
				firstErr = updErr
			}
			continue
		}

		p.client.Log.Info("Marked attribute as plugin-protected",
			"field_id", rec.FieldID, "name", cpaField.Name)
	}

	return firstErr
}
