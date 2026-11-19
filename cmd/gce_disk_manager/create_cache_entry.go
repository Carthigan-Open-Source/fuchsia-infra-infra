// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdCreateCacheEntry() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "create-cache-entry -builder-name <builder-name> [-cache-key <cache-key>] -log-level <log-level>",
		ShortDesc: "Capture the disk's state into a zonally available instant snapshot.",
		LongDesc:  "Capture the disk's state into a zonally available instant snapshot.",
		CommandRun: func() subcommands.CommandRun {
			c := &createCacheEntryRun{}
			c.Init()
			return c
		},
	}
}

type createCacheEntryRun struct {
	subcommands.CommandRunBase
	logLevel         logging.Level
	cacheKey         string
	builderName      string
	snapshotsPerDisk int
	sourceDisks      int
}

func (c *createCacheEntryRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to create cache entry for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to create cache entry for. Optional, defaults to builder-name.")
	// Default to 2 snapshots per source disk and 2 source disks (4 total snapshot replicas).
	// GCE enforces a rate limit of 6 disk provisions per instant snapshot per hour.
	// Distributing snapshots across multiple source disks scales zonal read throughput to
	// ~23 reads/hr (accounting for 1 clone used to seed secondary disks) to absorb concurrent
	// Tryjob bursts without hitting GCE rate limits.
	c.Flags.IntVar(&c.snapshotsPerDisk, "snapshots-per-disk", 2, "Number of instant snapshots to create per source disk.")
	c.Flags.IntVar(&c.sourceDisks, "source-disks", 2, "Number of source disks to create snapshots across.")
}

func (c *createCacheEntryRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *createCacheEntryRun) main(ctx context.Context) error {
	if c.builderName == "" {
		return fmt.Errorf("--builder-name is required")
	}
	key := c.cacheKey
	if key == "" {
		key = c.builderName
	}

	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	if !isPostsubmit(ctx, vmDetails.InstanceName) {
		logging.Warningf(ctx, "Skipping create-cache-entry: VM instance %q is not a postsubmit (CI) machine", vmDetails.InstanceName)
		return nil
	}
	diskName, err := getMountedCacheDiskName(DefaultProcMountsPath, "/dev/disk/by-id", DefaultSharedCacheMountPoint)
	if err != nil {
		return fmt.Errorf("unable to get mounted cache disk name: %w", err)
	}
	if diskName == "" {
		return fmt.Errorf("no cache disk mounted at %s", DefaultSharedCacheMountPoint)
	}
	syncFileSystem(ctx)
	if err := unmountCacheDisk(ctx, diskName); err != nil {
		return fmt.Errorf("failed to unmount cache: %w", err)
	}
	if err := detachDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("failed to detach disk: %w", err)
	}
	generationID := fmt.Sprintf("%d", time.Now().UnixNano())
	createdSnapshots, sourceDisksCount, err := createSnapshotsAcrossSourceDisks(ctx, *vmDetails, diskName, key, c.snapshotsPerDisk, c.sourceDisks, generationID)
	if err != nil {
		if delErr := deleteDisk(ctx, *vmDetails, diskName); delErr != nil {
			logging.Warningf(ctx, "Failed to clean up detached primary disk %s after snapshot error: %v", diskName, delErr)
		}
		return fmt.Errorf("failed to create snapshots from disk: %w", err)
	}

	if c.cacheKey != "" && c.cacheKey != c.builderName {
		logging.Infof(ctx, "Successfully created %d cache snapshot(s) across %d source disk(s) for builder: %s with cache key: %s (generation: %s)", createdSnapshots, sourceDisksCount, c.builderName, c.cacheKey, generationID)
	} else {
		logging.Infof(ctx, "Successfully created %d cache snapshot(s) across %d source disk(s) for builder: %s (generation: %s)", createdSnapshots, sourceDisksCount, c.builderName, generationID)
	}
	return nil
}
