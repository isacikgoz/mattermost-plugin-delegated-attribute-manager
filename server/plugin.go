// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import (
	"fmt"
	"net/http"
	"runtime/debug"
	"sync"

	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/plugin"
	"github.com/mattermost/mattermost/server/public/pluginapi"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/api"
	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// Plugin-specific WebSocket events. The webapp listens for them as
// `custom_<pluginid>_<name>`.
const (
	wsEventOwnerStatusChanged = "owner_status_changed"
	wsEventAccessChanged      = "access_changed"
	wsEventAttributesChanged  = "attributes_changed"
)

// Plugin is the Mattermost plugin entry point. It owns the
// long-lived plugin state (KV stores, REST API, cached CPA group id)
// and implements both the `plugin.MattermostPlugin` lifecycle hooks
// and the `api.Deps` interface that the api package depends on.
type Plugin struct {
	plugin.MattermostPlugin

	client *pluginapi.Client

	cpaGroupID      string
	ownersStore     *store.OwnersStore
	attributesStore *store.AttributesStore
	api             *api.API

	configurationLock sync.RWMutex
	configuration     *configuration
}

// OnActivate wires up the plugin client, KV-backed stores, and REST
// API. The protection-repair migration is fired asynchronously so a
// slow upstream cannot blow the activation deadline.
func (p *Plugin) OnActivate() error {
	p.client = pluginapi.NewClient(p.API, p.Driver)

	group, err := p.client.Property.GetPropertyGroup(model.CustomProfileAttributesPropertyGroupName)
	if err != nil {
		return fmt.Errorf("failed to get Custom Profile Attributes group: %w", err)
	}
	p.cpaGroupID = group.ID

	p.ownersStore = store.NewOwnersStore(p.client)
	p.attributesStore = store.NewAttributesStore(p.client)
	p.api = api.New(p)

	go p.runProtectionRepair()

	return nil
}

// OnDeactivate is a no-op now that all background work is gone.
func (p *Plugin) OnDeactivate() error {
	return nil
}

// ServeHTTP is the plugin gateway entry point and forwards every
// request to the API router built at activation time. The
// gateway-supplied *plugin.Context (carrying session id, IP,
// user agent, request id, ...) is stashed on the request context so
// the audit layer can populate `model.AuditEventActor` consistently
// across handlers.
func (p *Plugin) ServeHTTP(c *plugin.Context, w http.ResponseWriter, r *http.Request) {
	if p.api == nil {
		http.Error(w, "Plugin is not ready", http.StatusServiceUnavailable)
		return
	}
	r = r.WithContext(api.WithPluginContext(r.Context(), c))
	p.api.ServeHTTP(w, r)
}

// runProtectionRepair runs the self-healing migration in a goroutine
// with a panic recovery so a bad migration cannot take the plugin
// process down.
func (p *Plugin) runProtectionRepair() {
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
}

// ----------------------------------------------------------------------------
// api.Deps implementation
// ----------------------------------------------------------------------------

// Client returns the pluginapi client used for Mattermost-side calls.
func (p *Plugin) Client() *pluginapi.Client { return p.client }

// PluginID returns the plugin's manifest id, used as the
// `source_plugin_id` attr we stamp on every CPA field we own.
func (p *Plugin) PluginID() string { return manifest.Id }

// CPAGroupID returns the cached Custom Profile Attributes group id.
func (p *Plugin) CPAGroupID() string { return p.cpaGroupID }

// OwnersStore returns the KV-backed owners store.
func (p *Plugin) OwnersStore() *store.OwnersStore { return p.ownersStore }

// AttributesStore returns the KV-backed attributes store.
func (p *Plugin) AttributesStore() *store.AttributesStore { return p.attributesStore }

// PublishAccessChanged broadcasts a per-user WebSocket event so the
// affected user's connected sessions re-evaluate the product-switcher
// entry visibility. We emit two event names for backwards
// compatibility -- newer webapp builds listen for `access_changed`,
// older ones for `owner_status_changed`.
func (p *Plugin) PublishAccessChanged(userID string) {
	if userID == "" {
		return
	}
	p.API.PublishWebSocketEvent(
		wsEventAccessChanged,
		map[string]any{},
		&model.WebsocketBroadcast{UserId: userID},
	)
	p.API.PublishWebSocketEvent(
		wsEventOwnerStatusChanged,
		map[string]any{},
		&model.WebsocketBroadcast{UserId: userID},
	)
}

// PublishAttributesChanged broadcasts a per-user WebSocket event so
// the affected users' sessions refresh their attribute list.
func (p *Plugin) PublishAttributesChanged(userIDs ...string) {
	for _, userID := range userIDs {
		if userID == "" {
			continue
		}
		p.API.PublishWebSocketEvent(
			wsEventAttributesChanged,
			map[string]any{},
			&model.WebsocketBroadcast{UserId: userID},
		)
	}
}

// LogAuditRec emits an audit record through the underlying plugin
// API. We forward to `p.API.LogAuditRec` because the pluginapi
// wrapper does not surface this entry point yet.
func (p *Plugin) LogAuditRec(rec *model.AuditRecord) {
	if rec == nil {
		return
	}
	p.API.LogAuditRec(rec)
}
