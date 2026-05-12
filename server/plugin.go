// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"runtime/debug"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"
	"github.com/pkg/errors"
)

// Plugin implements the interface expected by the Mattermost server to
// communicate between the server and plugin processes.
type Plugin struct {
	plugin.MattermostPlugin

	client *pluginapi.Client

	// cpaGroupID identifies the standard Custom Profile Attributes group.
	// Resolved once at activation and reused for every CPA call.
	cpaGroupID string

	ownersStore     *ownersStore
	attributesStore *attributesStore

	// api owns the gorilla/mux router and middleware chain. Built once
	// at activation and reused for every HTTP request via ServeHTTP.
	api *API

	configurationLock sync.RWMutex
	configuration     *configuration
}

// OnActivate wires up the plugin's API client and KV-backed stores. We no
// longer create or sync a hard-coded set of CPA fields here; field
// lifecycle is now driven by attribute owners through the plugin UI.
func (p *Plugin) OnActivate() error {
	p.client = pluginapi.NewClient(p.API, p.Driver)

	group, err := p.client.Property.GetPropertyGroup(model.CustomProfileAttributesPropertyGroupName)
	if err != nil {
		return errors.Wrap(err, "failed to get Custom Profile Attributes group")
	}
	p.cpaGroupID = group.ID

	p.ownersStore = newOwnersStore(p.client)
	p.attributesStore = newAttributesStore(p.client)

	p.api = newAPI(p)

	// Self-heal: any plugin-managed CPA field that predates the
	// `protected` enforcement is repaired here so the System Console
	// cannot mutate it after this activation. We dispatch in the
	// background so it never extends the plugin activation deadline
	// (Mattermost will shut down the plugin's RPC channel if OnActivate
	// blocks too long); panics are recovered so a bad migration cannot
	// take the plugin process down.
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				p.client.Log.Error("Recovered from panic during attribute protection repair",
					"panic", rec, "stack", string(debug.Stack()))
			}
		}()
		if err := p.repairAttributeProtection(); err != nil {
			p.client.Log.Warn("Attribute protection repair encountered errors",
				"error", err.Error())
		}
	}()

	return nil
}

// OnDeactivate has nothing to clean up now that the background sync job
// has been removed.
func (p *Plugin) OnDeactivate() error {
	return nil
}
