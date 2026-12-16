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

func cmdGetMountedDisk() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "get-mounted-disk [-mount-point <mount-point>] [-by-id-dir <path>] -log-level <log-level>",
		ShortDesc: "Print the GCE disk name of the cache disk currently mounted.",
		LongDesc:  "Inspects /proc/1/mounts and /dev/disk/by-id to find the GCE disk name mounted at mountPoint. Prints the disk name to stdout.",
		CommandRun: func() subcommands.CommandRun {
			c := &getMountedDiskRun{}
			c.Init()
			return c
		},
	}
}

type getMountedDiskRun struct {
	subcommands.CommandRunBase
	logLevel   logging.Level
	mountPoint string
	byIDDir    string
	mountsFile string
}

func (c *getMountedDiskRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.mountPoint, "mount-point", DefaultSharedCacheMountPoint, "Mount point to inspect.")
	c.Flags.StringVar(&c.byIDDir, "by-id-dir", "/dev/disk/by-id", "Path to /dev/disk/by-id directory.")
}

func (c *getMountedDiskRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	mountsFile := c.mountsFile
	if mountsFile == "" {
		mountsFile = DefaultProcMountsPath
	}

	diskName, err := getMountedCacheDiskName(mountsFile, c.byIDDir, c.mountPoint)
	if err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	if diskName == "" {
		logging.Infof(ctx, "No cache disk mounted at %s", c.mountPoint)
		return 1
	}

	fmt.Fprintln(a.GetOut(), diskName)
	return 0
}
