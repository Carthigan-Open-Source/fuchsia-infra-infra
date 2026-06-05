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

func cmdPrepareForCleanBuild() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "prepare-for-clean-build -log-level <log-level>",
		ShortDesc: "Prepare the shared cache for clean builds.",
		LongDesc:  "Prepare the shared cache for clean builds.",
		CommandRun: func() subcommands.CommandRun {
			c := &prepareForCleanBuildRun{}
			c.Init()
			return c
		},
	}
}

type prepareForCleanBuildRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
}

func (c *prepareForCleanBuildRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
}

func (c *prepareForCleanBuildRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *prepareForCleanBuildRun) main(ctx context.Context) error {
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}
	diskName, err := getDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get disk name: %w", err)
	}
	err = createBlankDisk(ctx, *vmDetails, 400, diskName)
	if err != nil {
		return fmt.Errorf("failed to create a blank disk: %w", err)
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
