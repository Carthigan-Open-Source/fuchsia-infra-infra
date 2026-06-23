// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdDeleteOldCacheEntries() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "delete-old-cache-entries -projects <projects> -zones <zones> -log-level <log-level>",
		ShortDesc: "Delete old cache entries by deleting their source disks.",
		LongDesc: "Delete old cache entries by deleting their source disks. Keeps only the latest snapshot for each builder per zone. " +
			"Requires projects to be specified. Zones are optional. All zones are checked if no zones are specified. " +
			"Snapshots without a builder label are ignored.",
		CommandRun: func() subcommands.CommandRun {
			c := &deleteOldCacheEntriesRun{}
			c.Init()
			return c
		},
	}
}

type deleteOldCacheEntriesRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
	projects string
	zones    string
}

func (c *deleteOldCacheEntriesRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.projects, "projects", "", "Comma-separated list of GCP Project IDs. Required.")
	c.Flags.StringVar(&c.zones, "zones", "", "Comma-separated list of GCE Zones to check. Defaults to all zones.")
}

func (c *deleteOldCacheEntriesRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *deleteOldCacheEntriesRun) main(ctx context.Context) error {
	if c.projects == "" {
		return fmt.Errorf("-projects is required")
	}

	targetProjects := strings.Split(c.projects, ",")
	for i, p := range targetProjects {
		targetProjects[i] = strings.TrimSpace(p)
	}

	var targetZones []string
	if c.zones != "" {
		targetZones = strings.Split(c.zones, ",")
		for i, z := range targetZones {
			targetZones[i] = strings.TrimSpace(z)
		}
		logging.Infof(ctx, "Target zones: %v", targetZones)
	} else {
		logging.Infof(ctx, "No zones provided. Checking all zones.")
	}

	for _, project := range targetProjects {
		if project == "" {
			logging.Warningf(ctx, "Empty project ID detected in target projects. Skipping.")
			continue
		}
		logging.Infof(ctx, "Cleaning up project: %s", project)
		if err := cleanupProjectAggregated(ctx, project, targetZones); err != nil {
			logging.Errorf(ctx, "Failed to cleanup project %s: %v", project, err)
		}
	}

	return nil
}
