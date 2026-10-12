// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdSweepOrphanedCacheDisks() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "sweep-orphaned-cache-disks [-projects <projects>] [-zones <zones>] [-orphan-grace-period <duration>] -log-level <log-level>",
		ShortDesc: "Sweep and delete orphaned cache disks that are unattached and have no snapshots.",
		LongDesc: "Sweep and delete orphaned cache disks that are unattached, have no dependent snapshots, and have existed for longer than the grace period. " +
			"If projects is not specified, it defaults to the current project detected from GCE metadata. " +
			"If zones is not specified, it dynamically checks all zones in the project.",
		CommandRun: func() subcommands.CommandRun {
			c := &sweepOrphanedCacheDisksRun{}
			c.Init()
			return c
		},
	}
}

type sweepOrphanedCacheDisksRun struct {
	subcommands.CommandRunBase
	logLevel          logging.Level
	projects          string
	zones             string
	orphanGracePeriod time.Duration
}

func (c *sweepOrphanedCacheDisksRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.projects, "projects", "", "Comma-separated list of GCP Project IDs. Optional, defaults to current project.")
	c.Flags.StringVar(&c.zones, "zones", "", "Comma-separated list of GCE Zones to check. Optional, defaults to checking all zones in the project.")
	c.Flags.DurationVar(&c.orphanGracePeriod, "orphan-grace-period", DefaultOrphanDiskMinAge, "Minimum age for an unattached cache disk with 0 snapshots to be deleted.")
}

func (c *sweepOrphanedCacheDisksRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *sweepOrphanedCacheDisksRun) main(ctx context.Context) error {
	var targetProjects []string
	var targetZones []string

	if c.projects == "" {
		vmDetails, err := getVMDetails(ctx)
		if err != nil {
			return fmt.Errorf("unable to fetch VM metadata: %w", err)
		}
		targetProjects = []string{vmDetails.ProjectID}
		logging.Infof(ctx, "Defaulting to current project %s from metadata", vmDetails.ProjectID)
	} else {
		targetProjects = strings.Split(c.projects, ",")
	}
	if c.zones != "" {
		targetZones = strings.Split(c.zones, ",")
	}

	var filteredProjects []string
	for _, p := range targetProjects {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			filteredProjects = append(filteredProjects, trimmed)
		}
	}
	targetProjects = filteredProjects

	var filteredZones []string
	for _, z := range targetZones {
		trimmed := strings.TrimSpace(z)
		if trimmed != "" {
			filteredZones = append(filteredZones, trimmed)
		}
	}
	targetZones = filteredZones

	if len(targetZones) > 0 {
		logging.Infof(ctx, "Target zones: %v", targetZones)
	} else {
		logging.Infof(ctx, "No zones provided. Checking all zones.")
	}

	for _, project := range targetProjects {
		logging.Infof(ctx, "Sweeping orphaned cache disks in project %s (grace period: %v)...", project, c.orphanGracePeriod)
		if err := sweepOrphanedCacheDisks(ctx, project, targetZones, c.orphanGracePeriod); err != nil {
			logging.Errorf(ctx, "Failed to sweep orphaned cache disks in project %s: %v", project, err)
		}
	}

	return nil
}
