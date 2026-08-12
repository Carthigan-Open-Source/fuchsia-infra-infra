// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"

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
}

func (c *createCacheEntryRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to create cache entry for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to create cache entry for. Optional, fallback to builder-name.")
	// Default to 2 snapshots per source disk. GCE enforces a rate limit of 6 disk creations per snapshot
	// per hour (RESOURCE_OPERATION_RATE_EXCEEDED). Creating 2 replicas doubles zonal throughput to 12 reads/hr
	// to handle concurrent Tryjob bursts while adding zero incremental disk storage cost (blocks are shared).
	c.Flags.IntVar(&c.snapshotsPerDisk, "snapshots-per-disk", 2, "Number of instant snapshots to create from the source disk.")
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
	diskName, err := getCurrentDiskName()
	if err != nil {
		return fmt.Errorf("unable to get current disk name: %w", err)
	}
	syncFileSystem(ctx)
	if err := unmountCache(ctx); err != nil {
		return fmt.Errorf("failed to unmount cache: %w", err)
	}
	if err := detachDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("failed to detach disk: %w", err)
	}
	if err := createSnapshotsFromDisk(ctx, *vmDetails, diskName, key, c.snapshotsPerDisk); err != nil {
		return fmt.Errorf("failed to create snapshots from disk: %w", err)
	}

	if c.cacheKey != "" && c.cacheKey != c.builderName {
		logging.Infof(ctx, "Successfully created %d cache snapshot(s) from disk %s for builder: %s with cache key: %s", c.snapshotsPerDisk, diskName, c.builderName, c.cacheKey)
	} else {
		logging.Infof(ctx, "Successfully created %d cache snapshot(s) from disk %s for builder: %s", c.snapshotsPerDisk, diskName, c.builderName)
	}
	return nil
}
