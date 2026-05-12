// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Package api hosts the plugin's REST surface. The router, middleware
// chain, request handlers, and audit logging all live here. The
// outside world communicates with this package through the `Deps`
// interface so the API can be unit-tested without spinning up the
// full Plugin lifecycle.
package api

import (
	"github.com/mattermost/mattermost/server/public/model"
	"github.com/mattermost/mattermost/server/public/pluginapi"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// Deps is the surface area the API package needs from the rest of
// the plugin. Defining it as an interface keeps the package
// independent (no import cycle with the root package) and makes the
// API trivial to set up in tests with a stub implementation.
type Deps interface {
	// Client returns the pluginapi client used for Mattermost-side
	// calls (user lookups, permission checks, CPA RPCs).
	Client() *pluginapi.Client

	// PluginID returns the plugin's manifest id, used as the
	// `source_plugin_id` attr we stamp on every CPA field we own.
	PluginID() string

	// CPAGroupID returns the cached Custom Profile Attributes group
	// id, resolved once at activation time.
	CPAGroupID() string

	// OwnersStore returns the KV-backed store that tracks which
	// users have been promoted to "attribute owner" by an admin.
	OwnersStore() *store.OwnersStore

	// AttributesStore returns the KV-backed store that tracks which
	// CPA fields the plugin owns and who can manage them.
	AttributesStore() *store.AttributesStore

	// PublishAccessChanged broadcasts a per-user WebSocket event
	// telling the affected user's connected sessions to re-evaluate
	// the product-switcher entry visibility.
	PublishAccessChanged(userID string)

	// PublishAttributesChanged broadcasts a per-user WebSocket event
	// telling the affected users' sessions to refresh their
	// attribute list.
	PublishAttributesChanged(userIDs ...string)

	// LogAuditRec emits an audit record through the underlying plugin
	// API. The pluginapi.Client wrapper does not surface
	// `LogAuditRec`, so we expose it here so the api package never
	// has to touch `plugin.API` directly.
	LogAuditRec(rec *model.AuditRecord)
}
