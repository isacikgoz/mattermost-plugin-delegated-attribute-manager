// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"context"

	"github.com/mattermost/mattermost/server/public/plugin"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// contextKey is the unexported key type required by `context.WithValue`
// to avoid cross-package key collisions.
type contextKey string

const (
	ctxKeyCallerID      contextKey = "caller_id"
	ctxKeyAttribute     contextKey = "attribute_record"
	ctxKeyPluginContext contextKey = "plugin_context"
)

func withCallerID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKeyCallerID, id)
}

// callerIDFromContext returns the authenticated user id stashed by the
// `requireSession` middleware. Empty string means the request did not
// pass through that middleware (a programming error in our routing).
func callerIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyCallerID).(string)
	return id
}

func withAttributeRecord(ctx context.Context, rec store.Record) context.Context {
	return context.WithValue(ctx, ctxKeyAttribute, rec)
}

// attributeRecordFromContext returns the record loaded by the
// `requireFieldOwner` middleware (or its `ownerOnly` per-route
// flavor). The boolean is false when the route did not pass through
// that middleware -- handlers that depend on the record should be
// behind one of those middlewares.
func attributeRecordFromContext(ctx context.Context) (store.Record, bool) {
	rec, ok := ctx.Value(ctxKeyAttribute).(store.Record)
	return rec, ok
}

// WithPluginContext stashes the *plugin.Context that the Mattermost
// gateway passed to ServeHTTP onto the request context so handlers
// (specifically the Auditor) can populate the actor with session id,
// IP, user agent, etc. Exported because the plugin's ServeHTTP
// (which lives in the root package) wires it.
func WithPluginContext(ctx context.Context, pc *plugin.Context) context.Context {
	if pc == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyPluginContext, pc)
}

// pluginContextFromContext returns the gateway-supplied plugin
// context. The boolean is false when the request did not flow
// through Plugin.ServeHTTP -- typical in unit tests, where the
// Auditor falls back to whatever it can read from the http.Request.
func pluginContextFromContext(ctx context.Context) (*plugin.Context, bool) {
	pc, ok := ctx.Value(ctxKeyPluginContext).(*plugin.Context)
	return pc, ok
}
