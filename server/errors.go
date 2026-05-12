// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package main

import "github.com/mattermost/mattermost/server/public/model"

// safeAppErr normalizes the *model.AppError typed-nil pattern returned
// by some pluginapi methods. See server/api/errors.go for the long
// explanation; this is the same helper, exposed in the root package
// for use from the protection-repair migration.
func safeAppErr(err error) error {
	if err == nil {
		return nil
	}
	if appErr, ok := err.(*model.AppError); ok && appErr == nil {
		return nil
	}
	return err
}
