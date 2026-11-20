// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import "time"

const (
	HyperdiskSizeGB                = 325
	HyperdiskProvisionedIOPS       = 160000
	HyperdiskProvisionedThroughput = 2400

	// TryCacheMaxAge defines the maximum age of a cache entry considered valid for Presubmit (Try) builds.
	// On active builders with daily clean rebuilds, the oldest of the 5 retained generations is based on a
	// clean build that is at most ~5 days to a week old (worst case). Setting a 4-week upper bound ensures
	// cache hit rates remain high across low-frequency builders, long holiday periods, and weekends.
	TryCacheMaxAge = 4 * 7 * 24 * time.Hour

	// CICacheMaxAge defines the proactive refresh threshold for Postsubmit (CI) builds.
	// At 48 hours, CI builds ignore existing snapshots and perform clean builds to seed fresh cache entries,
	// ensuring clean rebuilds every 2 days to keep the cache modern while reducing redundant clean builds
	// across low-frequency builders and bridging weekends cleanly.
	CICacheMaxAge = 48 * time.Hour

	// DefaultMaxRetainedGenerations defines the default maximum number of source disk generations
	// retained per cache key in a zone. Setting this to 1 retains the latest generation of source disks
	// across zones, strictly capping fleet-wide static disk storage well within regional quotas
	// while providing sufficient snapshot replicas for Tryjob read bursts.
	DefaultMaxRetainedGenerations = 1

	// MinCacheDiskSizeGB defines the minimum size of a provisioned cache disk on regular VMs.
	// This ensures the disk has sufficient physical capacity to hold monolithic Fuchsia build
	// trees (~750 GB - 1 TB) even when the host VM already has a large boot or secondary disk.
	MinCacheDiskSizeGB = 1000

	// LargeMachineMinCores defines the vCPU threshold above which a VM is classified as a
	// large machine (e.g., c3d-standard-60, c3-standard-88) that runs the largest builders.
	LargeMachineMinCores = 60

	// LargeMachineMinCacheDiskSizeGB defines the minimum cache disk size on large VMs.
	// Coverage/asan builders on large VMs can exceed 1.5 TB on disk after ext4 overhead,
	// so large VMs require a higher floor than regular VMs even when subtracting large
	// attached pd-ssd boot disks (e.g., 2,000 GB on c3-standard-88).
	LargeMachineMinCacheDiskSizeGB = 1800

	// DefaultOrphanDiskMinAge defines the minimum age for an unattached cache disk with no
	// instant snapshots to be considered orphaned and eligible for garbage collection.
	// Setting this to 2 hours provides ample margin beyond maximum mount (10m) and
	// snapshot creation (7.5m) timeouts to prevent racing active in-flight operations.
	DefaultOrphanDiskMinAge = 2 * time.Hour

	// InProgressGenerationMaxIdle defines the maximum time since a generation's
	// most recent snapshot during which the generation is considered actively in
	// progress if it has fewer replicas than another valid generation for the same
	// cache key. During create-cache-entry, snapshots are created at 30-second
	// intervals per source disk, so an active generation adds new snapshots well
	// within this window.
	InProgressGenerationMaxIdle = 2 * time.Minute

	// DefaultSharedCacheMountPoint defines the standard mount point for shared cache disks.
	DefaultSharedCacheMountPoint = "/mnt/shared-cache"

	// DefaultSharedCachePoolDir defines the base directory where persistent pool mounts
	// for warm attached cache disks are maintained in the host kernel namespace.
	DefaultSharedCachePoolDir = "/mnt/shared-cache-pool"

	// DefaultProcMountsPath defines the PID 1 mount table path inspected to match
	// mount_disk's nsenter -t 1 -m namespace rather than the child service namespace.
	DefaultProcMountsPath = "/proc/1/mounts"

	// DefaultLRURegistryPath defines the local filesystem path where the
	// multi-disk pool registry and LRU access records are stored.
	DefaultLRURegistryPath = "/var/tmp/shared_cache_lru.json"

	// DefaultMaxPoolDisks defines the maximum number of cache disks concurrently
	// attached to a single bot. When attached disks exceed this threshold, the
	// least recently used warm disks are evicted.
	DefaultMaxPoolDisks = 3

	// DefaultPoolIdleTTL defines the maximum idle duration before a warm disk
	// in the pool is considered expired and eligible for eviction.
	DefaultPoolIdleTTL = 3 * time.Hour

	// DefaultPoolMaxLifetime defines the absolute maximum lifetime before a warm
	// disk in the pool is considered expired and eligible for eviction.
	DefaultPoolMaxLifetime = 24 * time.Hour
)
