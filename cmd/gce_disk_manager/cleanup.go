// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdCleanup() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "cleanup [-disk-name <disk-name>] -log-level <log-level>",
		ShortDesc: "Cleanup the shared cache.",
		LongDesc:  "Cleanup the shared cache.",
		CommandRun: func() subcommands.CommandRun {
			c := &cleanupRun{}
			c.Init()
			return c
		},
	}
}

type cleanupRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
	diskName string
}

func (c *cleanupRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.diskName, "disk-name", "", "Specific cache disk name to detach and delete. Optional, defaults to the mounted or newest attached cache disk.")
}

func (c *cleanupRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *cleanupRun) main(ctx context.Context) error {
	mountedDisk := getMountedCacheDiskName("/proc/mounts", "/dev/disk/by-id", "/mnt/shared-cache")
	diskName := c.diskName

	if diskName == "" {
		if mountedDisk != "" {
			diskName = mountedDisk
		} else {
			var diskErr error
			diskName, diskErr = getCurrentDiskName()
			if diskErr != nil {
				if os.IsNotExist(diskErr) {
					logging.Infof(ctx, "No active cache disk attached to the VM. Nothing to clean up.")
					return nil
				}
				return fmt.Errorf("unable to get disk name: %w", diskErr)
			}
		}
		if err := unmountCache(ctx); err != nil {
			logging.Errorf(ctx, "Failed to unmount the disk: %v.", err)
		}
	} else if mountedDisk == diskName {
		if err := unmountCache(ctx); err != nil {
			logging.Errorf(ctx, "Failed to unmount the disk %s: %v.", diskName, err)
		}
	}

	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	if err = detachDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("unable to detach the disk: %w", err)
	}
	if err = deleteDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("unable to delete the disk: %w", err)
	}

	logging.Infof(ctx, "Disk %s cleaned up successfully.", diskName)
	return nil
}
