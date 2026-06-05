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

func cmdAttachDisk() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "attach-disk -log-level <log-level>",
		ShortDesc: "Attach a disk to store the checkout and build artifacts to cache.",
		LongDesc:  "Attach a disk to store the checkout and build artifacts to cache.",
		CommandRun: func() subcommands.CommandRun {
			c := &attachDiskRun{}
			c.Init()
			return c
		},
	}
}

type attachDiskRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
}

func (c *attachDiskRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
}

func (c *attachDiskRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *attachDiskRun) main(ctx context.Context) error {
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}
	diskName, err := getDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get disk name: %w", err)
	}
	if err = attachDisk(ctx, *vmDetails, diskName); err != nil {
		return err
	}
	if err = runMountCacheBinary(ctx); err != nil {
		return err
	}
	logging.Infof(ctx, "Disk %s mounted successfully.", diskName)
	return nil
}
