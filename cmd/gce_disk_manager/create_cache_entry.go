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
		UsageLine: "create-cache-entry -builder-name <builder-name> -log-level <log-level>",
		ShortDesc: "Capture the disk's state into a zonally available instant snapshot using builder name.",
		LongDesc:  "Capture the disk's state into a zonally available instant snapshot using builder name.",
		CommandRun: func() subcommands.CommandRun {
			c := &createCacheEntryRun{}
			c.Init()
			return c
		},
	}
}

type createCacheEntryRun struct {
	subcommands.CommandRunBase
	logLevel    logging.Level
	builderName string
}

func (c *createCacheEntryRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to create cache entry for.")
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
	if err := createSnapshotFromDisk(ctx, *vmDetails, diskName, c.builderName); err != nil {
		return fmt.Errorf("failed to create snapshot from disk: %w", err)
	}

	logging.Infof(ctx, "Successfully created cache snapshot from disk %s for builder %s", diskName, c.builderName)
	return nil
}
