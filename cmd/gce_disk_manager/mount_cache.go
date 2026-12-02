// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdMountCache() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "mount-cache -builder-name <builder-name> [-cache-key <cache-key>] [-max-retained-generations <n>] -log-level <log-level>",
		ShortDesc: "Mount a shared cache disk, preparing a clean build if needed.",
		LongDesc:  "Mount a shared cache disk, preparing a clean build if needed.",
		CommandRun: func() subcommands.CommandRun {
			c := &mountCacheRun{}
			c.Init()
			return c
		},
	}
}

type mountCacheRun struct {
	subcommands.CommandRunBase
	logLevel               logging.Level
	cacheKey               string
	builderName            string
	maxRetainedGenerations int
}

func (c *mountCacheRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to check cache image for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to check cache image for. Optional, defaults to builder-name.")
	c.Flags.IntVar(&c.maxRetainedGenerations, "max-retained-generations", DefaultMaxRetainedGenerations, "Maximum number of snapshot generations to attempt before falling back to clean build.")
}

func (c *mountCacheRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *mountCacheRun) main(ctx context.Context) error {
	if c.builderName == "" {
		return fmt.Errorf("--builder-name is required")
	}
	cacheKey := c.cacheKey
	if cacheKey == "" {
		cacheKey = c.builderName
	}
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	validSnapshots, err := getValidInstantSnapshots(ctx, *vmDetails, cacheKey)
	if err == nil {
		validSnapshots = filterSnapshotsForVM(ctx, *vmDetails, validSnapshots)
	}

	var lastSeenCreationTime time.Time
	if len(validSnapshots) > 0 {
		if t, ok := getNewestSnapshotTimestamp(validSnapshots); ok {
			lastSeenCreationTime = t
		}
	}

	if err == nil && len(validSnapshots) > 0 {
		mounted, mountErr := c.tryMountGenerations(ctx, vmDetails, validSnapshots, cacheKey)
		if mounted {
			return nil
		}

		// State-based recovery: check if a newer snapshot generation was published while
		// we were attempting to mount the older generation. This handles any race condition
		// and accounts for GCE snapshot indexing/discovery latency.
		const maxRefreshAttempts = 3
		for refreshAttempt := 1; refreshAttempt <= maxRefreshAttempts; refreshAttempt++ {
			if refreshAttempt > 1 {
				logging.Infof(ctx, "Waiting 2 seconds before re-checking for newly published snapshots (attempt %d/%d)...",
					refreshAttempt, maxRefreshAttempts)
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(2 * time.Second):
				}
			}

			freshSnapshots, refreshErr := getValidInstantSnapshots(ctx, *vmDetails, cacheKey)
			if refreshErr == nil {
				freshSnapshots = filterSnapshotsForVM(ctx, *vmDetails, freshSnapshots)
			}
			if refreshErr != nil || len(freshSnapshots) == 0 {
				continue
			}
			if !hasNewerSnapshotGeneration(freshSnapshots, lastSeenCreationTime) {
				continue
			}

			latestTimestamp, _ := getNewestSnapshotTimestamp(freshSnapshots)
			logging.Infof(ctx, "Detected newer cache generation published during mount (created %s, previous newest was %s). Retrying mount with fresh generation...",
				freshSnapshots[0].GetCreationTimestamp(), lastSeenCreationTime.Format(time.RFC3339))
			lastSeenCreationTime = latestTimestamp

			freshMounted, freshErr := c.tryMountGenerations(ctx, vmDetails, freshSnapshots, cacheKey)
			if freshMounted {
				return nil
			}
			mountErr = freshErr
		}

		logging.Warningf(ctx, "All attempted snapshot generation(s) failed (last error: %v). Falling back to clean build.", mountErr)
	} else if err != nil {
		if c.cacheKey != "" && c.cacheKey != c.builderName {
			logging.Warningf(ctx, "Could not get valid instant snapshots for builder: %s with cache key: %s: %v", c.builderName, cacheKey, err)
		} else {
			logging.Warningf(ctx, "Could not get valid instant snapshots for builder: %s: %v", c.builderName, err)
		}
	}

	cleanDiskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get clean disk name: %w", err)
	}
	if c.cacheKey != "" && c.cacheKey != c.builderName {
		logging.Infof(ctx, "Preparing for a clean build for builder: %s with cache key: %s on disk %s.", c.builderName, cacheKey, cleanDiskName)
	} else {
		logging.Infof(ctx, "Preparing for a clean build for builder: %s on disk %s.", c.builderName, cleanDiskName)
	}
	var diskCreated, diskAttached bool
	if _, err := createBlankDisk(ctx, *vmDetails, cleanDiskName); err != nil {
		return fmt.Errorf("failed to create a blank disk: %w", err)
	}
	diskCreated = true
	if err := attachDisk(ctx, *vmDetails, cleanDiskName); err != nil {
		logging.Warningf(ctx, "Failed to attach clean cache disk %s: %v. Cleaning up...", cleanDiskName, err)
		cleanupFailedMountDisk(ctx, *vmDetails, cleanDiskName, diskCreated, diskAttached)
		return err
	}
	diskAttached = true
	if err := mountCleanCache(ctx, cleanDiskName); err != nil {
		logging.Warningf(ctx, "Failed to mount clean cache disk %s: %v. Cleaning up...", cleanDiskName, err)
		cleanupFailedMountDisk(ctx, *vmDetails, cleanDiskName, diskCreated, diskAttached)
		return err
	}

	logging.Infof(ctx, "Disk %s mounted successfully.", cleanDiskName)
	return nil
}

// filterSnapshotsForVM drops undersized snapshots on postsubmit (CI) VMs so CI
// builds fall back to a fresh full-size disk instead of perpetuating an old,
// smaller ext4 filesystem across floor increases. Trybots keep using existing
// snapshots until CI publishes the new full-size generation.
func filterSnapshotsForVM(ctx context.Context, vmDetails VMDetails, snapshots []*computepb.InstantSnapshot) []*computepb.InstantSnapshot {
	if !isPostsubmit(ctx, vmDetails.InstanceName) {
		return snapshots
	}
	cfg, err := getDiskConfig(vmDetails)
	if err != nil {
		logging.Warningf(ctx, "Unable to determine disk config for snapshot filtering: %v", err)
		return snapshots
	}
	if cfg.MinFloorGB <= 0 {
		return snapshots
	}
	var filtered []*computepb.InstantSnapshot
	var skipped int
	for _, snap := range snapshots {
		if snap.GetDiskSizeGb() < cfg.MinFloorGB {
			skipped++
			continue
		}
		filtered = append(filtered, snap)
	}
	if skipped > 0 {
		logging.Infof(ctx, "Skipping %d undersized snapshot(s) (< %d GB floor) on CI; %d snapshot(s) remaining.", skipped, cfg.MinFloorGB, len(filtered))
	}
	return filtered
}

// tryMountGenerations attempts to mount a cache disk from the provided snapshot generations.
// Returns true if a disk was successfully provisioned and mounted, or false with the last error encountered.
func (c *mountCacheRun) tryMountGenerations(ctx context.Context, vmDetails *VMDetails, snapshots []*computepb.InstantSnapshot, cacheKey string) (bool, error) {
	generations := selectGenerationsForMount(snapshots, c.maxRetainedGenerations, time.Now())
	maxGenerations := len(generations)
	var lastMountErr error
	for genIdx, pool := range generations {
		creationTime, _ := time.Parse(time.RFC3339, pool[0].GetCreationTimestamp())
		genAge := time.Since(creationTime).Truncate(time.Second)

		logging.Infof(ctx, "Attempting cache generation %d/%d (age: %v, %d snapshot replica(s))...",
			genIdx+1, maxGenerations, genAge, len(pool))

		// Randomize snapshot selection within the generation to evenly distribute read operations
		shuffled := make([]*computepb.InstantSnapshot, len(pool))
		copy(shuffled, pool)
		rand.Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})

		for _, snap := range shuffled {
			snapshotName := snap.GetName()
			baseCheckoutTime := snap.GetLabels()["base_checkout_time"]
			diskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
			if err != nil {
				return false, fmt.Errorf("unable to get disk name: %w", err)
			}
			logging.Infof(ctx, "Attempting to mount cache entry from snapshot %s onto disk %s...", snapshotName, diskName)

			var diskCreated, diskAttached bool
			mountErr := func() error {
				if err := createDiskFromSnapshot(ctx, *vmDetails, diskName, snapshotName, baseCheckoutTime); err != nil {
					return err
				}
				diskCreated = true
				if err := attachDisk(ctx, *vmDetails, diskName); err != nil {
					return err
				}
				diskAttached = true
				if err := mountExistingCacheEntry(ctx, diskName); err != nil {
					return err
				}
				return nil
			}()

			if mountErr == nil {
				if c.cacheKey != "" && c.cacheKey != c.builderName {
					logging.Infof(ctx, "Disk %s mounted successfully from snapshot %s (generation %d/%d, age: %v) for builder: %s with cache key: %s.",
						diskName, snapshotName, genIdx+1, maxGenerations, genAge, c.builderName, cacheKey)
				} else {
					logging.Infof(ctx, "Disk %s mounted successfully from snapshot %s (generation %d/%d, age: %v) for builder: %s.",
						diskName, snapshotName, genIdx+1, maxGenerations, genAge, c.builderName)
				}
				return true, nil
			}

			lastMountErr = mountErr
			logging.Warningf(ctx, "Failed to mount cache entry from snapshot %s onto disk %s: %v. Cleaning up...", snapshotName, diskName, mountErr)
			cleanupFailedMountDisk(ctx, *vmDetails, diskName, diskCreated, diskAttached)
		}

		if genIdx+1 < maxGenerations {
			logging.Warningf(ctx, "All %d snapshot replica(s) in generation %d/%d (age: %v) failed. Falling back to older generation...",
				len(pool), genIdx+1, maxGenerations, genAge)
		}
	}

	return false, lastMountErr
}

func cleanupFailedMountDisk(ctx context.Context, vmDetails VMDetails, diskName string, diskCreated, diskAttached bool) {
	canDelete := !diskAttached
	if diskAttached {
		canDetach := true
		mounted, err := isCacheDiskMounted(DefaultProcMountsPath, "/dev/disk/by-id", diskName)
		if err != nil {
			logging.Warningf(ctx, "Cleanup: check mount state for disk %s: %v", diskName, err)
			canDetach = false
		} else if mounted {
			if err := unmountCacheDisk(ctx, diskName); err != nil {
				logging.Warningf(ctx, "Cleanup: unmount disk %s: %v", diskName, err)
				canDetach = false
			}
		}
		if canDetach {
			if err := detachDisk(ctx, vmDetails, diskName); err != nil {
				logging.Warningf(ctx, "Cleanup: detach disk %s: %v", diskName, err)
			} else {
				canDelete = true
			}
		}
	}
	if diskCreated && canDelete {
		if err := deleteDisk(ctx, vmDetails, diskName); err != nil {
			logging.Warningf(ctx, "Cleanup: delete disk %s: %v", diskName, err)
		}
	}
}
