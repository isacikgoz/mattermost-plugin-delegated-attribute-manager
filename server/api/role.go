// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"slices"

	"github.com/isacikgoz/mattermost-plugin-delegated-attribute-manager/server/store"
)

// Role identifies the caller's relationship to a particular CPA
// attribute managed by this plugin. The constant values are the
// stable wire strings that ship in the `caller_role` JSON field on
// every attribute response; renaming them would be a breaking change
// for the webapp.
type Role string

const (
	// RoleNone signals that the caller has no relationship with the
	// attribute and must not see it in any list response.
	RoleNone Role = ""

	// RoleOwner is the user who created the attribute through the
	// plugin and is still on the global owners list.
	RoleOwner Role = "owner"

	// RoleDelegate is a user that an owner has granted assignment-
	// only rights to.
	RoleDelegate Role = "delegate"
)

// roleFor returns the caller's role for rec. It returns RoleNone if
// the caller has no relationship with the attribute. The
// callerIsOwner argument is precomputed by the caller (typically once
// per request) so this helper does not have to consult the owners
// store on every record in a list-style call.
func roleFor(rec store.Record, callerID string, callerIsOwner bool) Role {
	switch {
	case callerIsOwner && rec.OwnerUserID == callerID:
		return RoleOwner
	case slices.Contains(rec.Delegates, callerID):
		return RoleDelegate
	default:
		return RoleNone
	}
}
