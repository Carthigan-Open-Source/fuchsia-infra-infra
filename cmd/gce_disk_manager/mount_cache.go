// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"math/rand"

	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdMountCache() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "mount-cache -builder-name <builder-name> [-cache-key <cache-key>] -log-level <log-level>",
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
	logLevel    logging.Level
	cacheKey    string
	builderName string
}

func (c *mountCacheRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to check cache image for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to check cache image for. Optional, defaults to builder-name.")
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

	if err == nil && len(validSnapshots) > 0 {
		// Only keep snapshots from the most recent build to avoid using stale caches
		newestBaseTime := validSnapshots[0].GetLabels()["base_checkout_time"]
		var pool []*computepb.InstantSnapshot
		for _, snap := range validSnapshots {
			if snap.GetLabels()["base_checkout_time"] == newestBaseTime {
				pool = append(pool, snap)
			}
		}

		// Randomize snapshot selection to evenly distribute read operations across the snapshot pool
		shuffled := make([]*computepb.InstantSnapshot, len(pool))
		copy(shuffled, pool)
		rand.Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})

		var lastMountErr error
		for _, snap := range shuffled {
			snapshotName := snap.GetName()
			baseCheckoutTime := snap.GetLabels()["base_checkout_time"]
			diskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
			if err != nil {
				return fmt.Errorf("unable to get disk name: %w", err)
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
					logging.Infof(ctx, "Disk %s mounted successfully from snapshot %s for builder: %s with cache key: %s.", diskName, snapshotName, c.builderName, activeKey)
				} else {
					logging.Infof(ctx, "Disk %s mounted successfully from snapshot %s for builder: %s.", diskName, snapshotName, c.builderName)
				}
				return nil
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
		logging.Warningf(ctx, "All %d valid snapshot(s) in pool failed (last error: %v). Falling back to clean build.", len(shuffled), lastMountErr)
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
