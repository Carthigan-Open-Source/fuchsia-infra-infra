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

func cmdMountCache() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "mount-cache -builder-name <builder-name> -log-level <log-level>",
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
	builderName string
}

func (c *mountCacheRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to check cache image for.")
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
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}
	diskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get disk name: %w", err)
	}
	latestSnapshotName, baseCheckoutTime, err := getLatestInstantSnapshot(ctx, *vmDetails, c.builderName)
	if err == nil && latestSnapshotName != "" {
		if err := createDiskFromSnapshot(ctx, *vmDetails, diskName, latestSnapshotName, baseCheckoutTime, DiskSizeGB); err != nil {
			return fmt.Errorf("failed to create disk from snapshot: %w", err)
		}
		if err := attachDisk(ctx, *vmDetails, diskName); err != nil {
			return err
		}
		if err := mountExistingCacheEntry(ctx, diskName); err != nil {
			return err
		}
		logging.Infof(ctx, "Disk %s mounted successfully.", diskName)
		return nil
	}

	logging.Infof(ctx, "No instant snapshot found for builder %s, preparing for a clean build. (Details: %v)", c.builderName, err)
	if _, err := createBlankDisk(ctx, *vmDetails, diskName, DiskSizeGB); err != nil {
		return fmt.Errorf("failed to create a blank disk: %w", err)
	}
	if err := attachDisk(ctx, *vmDetails, diskName); err != nil {
		return err
	}
	if err := mountCleanCache(ctx, diskName); err != nil {
		return err
	}

	logging.Infof(ctx, "Disk %s mounted successfully.", diskName)
	return nil
}
