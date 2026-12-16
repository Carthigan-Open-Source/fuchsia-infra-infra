// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdGetLatestSnapshotZone() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "get-latest-snapshot-zone -builder-name <builder-name> [-cache-key <cache-key>] [-project <project>] [-zones <zones>] -log-level <log-level>",
		ShortDesc: "Print the GCP zone containing the latest valid cache entry for a cache key.",
		LongDesc: "Finds the latest valid instant snapshot for a cache key across zones. " +
			"Prints the zone name to stdout if found, or prints nothing if no valid snapshot exists or an error occurs.",
		CommandRun: func() subcommands.CommandRun {
			c := &getLatestSnapshotZoneRun{}
			c.Init()
			return c
		},
	}
}

type getLatestSnapshotZoneRun struct {
	subcommands.CommandRunBase
	logLevel    logging.Level
	project     string
	zones       string
	cacheKey    string
	builderName string
}

func (c *getLatestSnapshotZoneRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.project, "project", "", "GCP Project ID. Optional, defaults to current project from metadata.")
	c.Flags.StringVar(&c.zones, "zones", "", "Comma-separated list of GCE Zones to check. Optional, defaults to all zones.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to search cache entries for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to search cache entries for. Optional, defaults to builder-name.")
}

func (c *getLatestSnapshotZoneRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if c.builderName == "" {
		logging.Errorf(ctx, "builder-name flag is required")
		return 1
	}

	cacheKey := c.cacheKey
	if cacheKey == "" {
		cacheKey = c.builderName
	}

	if err := c.main(ctx, a.GetOut(), cacheKey); err != nil {
		logging.Errorf(ctx, "get-latest-snapshot-zone failed: %v", err)
		return 1
	}
	return 0
}

func (c *getLatestSnapshotZoneRun) main(ctx context.Context, out io.Writer, cacheKey string) error {
	project := c.project
	if project == "" {
		vmDetails, err := getVMDetails(ctx)
		if err != nil {
			return fmt.Errorf("project not specified and unable to fetch VM metadata: %w", err)
		}
		project = vmDetails.ProjectID
	}

	var targetZones []string
	if c.zones != "" {
		for _, z := range strings.Split(c.zones, ",") {
			if trimmed := strings.TrimSpace(z); trimmed != "" {
				targetZones = append(targetZones, trimmed)
			}
		}
	}

	zone, err := getLatestSnapshotZone(ctx, project, targetZones, cacheKey, TryCacheMaxAge)

	if err != nil {
		return err
	}

	if zone != "" {
		fmt.Fprintln(out, zone)
	}
	return nil
}
