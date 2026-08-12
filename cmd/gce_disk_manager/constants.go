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

	// CICacheMaxAge defines the proactive refresh threshold for Postsubmit (CI) builds.
	// At 18 hours, CI builds ignore existing snapshots and perform clean builds to seed fresh cache entries,
	// ensuring a new snapshot is available before the 24-hour Tryjob TTL expires (avoiding a cliff where all builders miss cache).
	CICacheMaxAge = 18 * time.Hour

	// CleanupGracePeriod defines the minimum age of a snapshot before its source disk can be deleted.
	// This prevents deleting source disks while concurrent CI snapshot creations are in-flight (which
	// can take over 90s due to GCE snapshot creation rate limits), and also ensures snapshots remain
	// available for tryjobs to provision disks from.
	CleanupGracePeriod = 1 * time.Hour
)
