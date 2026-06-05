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

func cmdCreateBlankDisk() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "new-blank-disk -log-level <log-level>",
		ShortDesc: "Create a blank disk to store the checkout and build artifacts to cache.",
		LongDesc:  "Create a blank disk to store the checkout and build artifacts to cache.",
		CommandRun: func() subcommands.CommandRun {
			c := &createBlankDiskRun{}
			c.Init()
			return c
		},
	}
}

type createBlankDiskRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
}

func (c *createBlankDiskRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
}

func (c *createBlankDiskRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *createBlankDiskRun) main(ctx context.Context) error {
	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}
	diskName, err := getDiskName(vmDetails.Zone, vmDetails.InstanceName)
	if err != nil {
		return fmt.Errorf("unable to get disk name: %w", err)
	}
	if err := createBlankDisk(ctx, *vmDetails, 400, diskName); err != nil {
		return fmt.Errorf("failed to create a blank disk: %w", err)
	}
	return nil
}
