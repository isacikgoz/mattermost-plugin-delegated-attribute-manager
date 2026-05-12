// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package api

import (
	"errors"

	"github.com/mattermost/mattermost/server/public/model"
)

// Sentinel errors used by handlers when stamping a failure status on
// an audit record. Keeping them as constants (rather than building
// errors.New per call site) makes audit-log queries deterministic and
// prevents internal phrasing from leaking into the audit
// `error.description` field.
var (
	errInvalidUserID        = errors.New("invalid user id")
	errUserDoesNotExist     = errors.New("user does not exist")
	errCallerNotOwner       = errors.New("caller is not the attribute owner")
	errCallerLostOwner      = errors.New("caller is no longer an attribute owner")
	errCannotDelegateToSelf = errors.New("owner is implicit and cannot be delegated to themselves")
	errFieldTypeUnsupported = errors.New("attribute type is not supported by this plugin")
)

// safeErr normalizes the *model.AppError typed-nil pattern. Several
// pluginapi methods declare `(T, error)` but assign the underlying
// `*model.AppError` directly to the error position; a nil
// `*model.AppError` then becomes a non-nil error interface
// (https://golang.org/doc/faq#nil_error). Without this helper every
// successful upstream call would still take the error branch and
// blow up later when something tries to read err.Error() on a nil
// receiver.
//
// Wrap every pluginapi-returned error with safeErr at the call site
// before testing or logging it. The root package keeps an identical
// helper (server/errors.go) for use from the protection-repair
// migration -- they are kept duplicated rather than living in a
// shared package because we want neither package importing the other.
func safeErr(err error) error {
	if err == nil {
		return nil
	}
	if appErr, ok := err.(*model.AppError); ok && appErr == nil {
		return nil
	}
	return err
}
