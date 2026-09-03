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
	primaryKey := c.cacheKey
	if primaryKey == "" {
		primaryKey = c.builderName
	}
	fallbackKey := c.builderName
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	activeKey := primaryKey
	validSnapshots, err := getValidInstantSnapshots(ctx, *vmDetails, primaryKey)
	if (err != nil || len(validSnapshots) == 0) && fallbackKey != "" && fallbackKey != primaryKey {
		logging.Infof(ctx, "No valid snapshots found for builder %s with primary cache key: %s, falling back to legacy builder name...", c.builderName, primaryKey)
		fallbackSnapshots, fallbackErr := getValidInstantSnapshots(ctx, *vmDetails, fallbackKey)
		if fallbackErr == nil && len(fallbackSnapshots) > 0 {
			validSnapshots = fallbackSnapshots
			activeKey = fallbackKey
			err = nil
			logging.Infof(ctx, "Found %d valid snapshot(s) for builder %s using fallback builder name %q", len(validSnapshots), c.builderName, fallbackKey)
		}
	}

	var lastSeenCreationTime time.Time
	if len(validSnapshots) > 0 {
		if t, ok := getNewestSnapshotTimestamp(validSnapshots); ok {
			lastSeenCreationTime = t
		}
	}

	if err == nil && len(validSnapshots) > 0 {
		mounted, mountErr := c.tryMountGenerations(ctx, vmDetails, validSnapshots, activeKey)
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

			freshSnapshots, refreshErr := getValidInstantSnapshots(ctx, *vmDetails, activeKey)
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

			freshMounted, freshErr := c.tryMountGenerations(ctx, vmDetails, freshSnapshots, activeKey)
			if freshMounted {
				return nil
			}
			mountErr = freshErr
		}

		logging.Warningf(ctx, "All attempted snapshot generation(s) failed (last error: %v). Falling back to clean build.", mountErr)
	} else if err != nil {
		if c.cacheKey != "" && c.cacheKey != c.builderName {
			logging.Warningf(ctx, "Could not get valid instant snapshots for builder: %s with cache key: %s: %v", c.builderName, primaryKey, err)
		} else {
			logging.Warningf(ctx, "Could not get valid instant snapshots for builder: %s: %v", c.builderName, err)
		}
	}

	cleanDiskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get clean disk name: %w", err)
	}
	if c.cacheKey != "" && c.cacheKey != c.builderName {
		logging.Infof(ctx, "Preparing for a clean build for builder: %s with cache key: %s on disk %s.", c.builderName, primaryKey, cleanDiskName)
	} else {
		logging.Infof(ctx, "Preparing for a clean build for builder: %s on disk %s.", c.builderName, cleanDiskName)
	}
	if _, err := createBlankDisk(ctx, *vmDetails, cleanDiskName); err != nil {
		return fmt.Errorf("failed to create a blank disk: %w", err)
	}
	if err := attachDisk(ctx, *vmDetails, cleanDiskName); err != nil {
		return err
	}
	if err := mountCleanCache(ctx, cleanDiskName); err != nil {
		return err
	}

	logging.Infof(ctx, "Disk %s mounted successfully.", cleanDiskName)
	return nil
}

// tryMountGenerations attempts to mount a cache disk from the provided snapshot generations.
// Returns true if a disk was successfully provisioned and mounted, or false with the last error encountered.
func (c *mountCacheRun) tryMountGenerations(ctx context.Context, vmDetails *VMDetails, snapshots []*computepb.InstantSnapshot, activeKey string) (bool, error) {
	generations := groupSnapshotsByGeneration(snapshots)

	maxGenLimit := c.maxRetainedGenerations
	if maxGenLimit <= 0 {
		maxGenLimit = DefaultMaxRetainedGenerations
	}
	maxGenerations := min(len(generations), maxGenLimit)
	var lastMountErr error
	for genIdx, pool := range generations {
		// Limit fallback attempts to the newest maxGenLimit generations.
		if genIdx >= maxGenLimit {
			logging.Infof(ctx, "Stopping fallback: reached maximum generation limit (%d/%d generations attempted)",
				genIdx, maxGenLimit)
			break
		}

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
						diskName, snapshotName, genIdx+1, maxGenerations, genAge, c.builderName, activeKey)
				} else {
					logging.Infof(ctx, "Disk %s mounted successfully from snapshot %s (generation %d/%d, age: %v) for builder: %s.",
						diskName, snapshotName, genIdx+1, maxGenerations, genAge, c.builderName)
				}
				return true, nil
			}

			lastMountErr = mountErr
			logging.Warningf(ctx, "Failed to mount cache entry from snapshot %s onto disk %s: %v. Cleaning up...", snapshotName, diskName, mountErr)
			if diskAttached {
				if err := detachDisk(ctx, *vmDetails, diskName); err != nil {
					logging.Warningf(ctx, "Cleanup: detach disk %s: %v", diskName, err)
				}
			}
			if diskCreated {
				if err := deleteDisk(ctx, *vmDetails, diskName); err != nil {
					logging.Warningf(ctx, "Cleanup: delete disk %s: %v", diskName, err)
				}
			}
		}

		if genIdx+1 < maxGenerations {
			logging.Warningf(ctx, "All %d snapshot replica(s) in generation %d/%d (age: %v) failed. Falling back to older generation...",
				len(pool), genIdx+1, maxGenerations, genAge)
		}
	}

	return false, lastMountErr
}
