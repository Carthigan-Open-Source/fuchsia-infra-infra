// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import "time"

const (
	PersistentDiskSizeGB           = 2000
	HyperdiskSizeGB                = 325
	HyperdiskProvisionedIOPS       = 160000
	HyperdiskProvisionedThroughput = 2400

	// TryCacheMaxAge defines the maximum age of a cache entry considered valid for Presubmit (Try) builds.
	// 24 hours maximizes cache reuse across tryjobs while ensuring code changes don't build against excessively stale artifacts.
	TryCacheMaxAge = 24 * time.Hour

	// MaxFallbackAge defines the maximum age of older snapshot generations that builds
	// can fall back to when newer snapshot generations hit rate limits.
	// 4.5 hours provides 2-4 active source disk generations while maintaining a 30-minute safety buffer
	// before the 5-hour CI deletion grace period.
	MaxFallbackAge = 4*time.Hour + 30*time.Minute

	// CICacheMaxAge defines the proactive refresh threshold for Postsubmit (CI) builds.
	// At 18 hours, CI builds ignore existing snapshots and perform clean builds to seed fresh cache entries,
	// ensuring a new snapshot is available before the 24-hour Tryjob TTL expires (avoiding a cliff where all builders miss cache).
	CICacheMaxAge = 18 * time.Hour

	// CleanupGracePeriod defines the minimum age of a snapshot before its source disk can be deleted by CI cleanup.
	// At 5 hours, this preserves 2-4 generations of source disks and instant snapshots in each zone,
	// providing massive restoration capacity for presubmit builds while eliminating race conditions with in-flight builds.
	// This prevents deleting source disks while concurrent CI snapshot creations are in-flight (which
	// can take over 90s due to GCE snapshot creation rate limits), and also ensures snapshots remain
	// available for tryjobs to provision disks from.
	CleanupGracePeriod = 5 * time.Hour
)
