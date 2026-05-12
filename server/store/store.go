// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Package store contains KV-backed persistence for the plugin.
//
// All write paths use `pluginapi.KVService.SetAtomicWithRetries` so
// concurrent writes from multiple plugin instances in a cluster
// reconcile via compare-and-swap rather than last-write-wins. Each
// store keeps its data under a single KV key for read efficiency; the
// dataset is small and the plugin authorization decisions need a
// consistent snapshot.
package store

import "slices"

// dedupSorted returns the input slice with duplicates and empty
// strings removed and the result sorted alphabetically. It is used
// when persisting any string-set (owners list, delegate list) so the
// on-disk shape is canonical and easy to diff in audit logs.
func dedupSorted(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}
