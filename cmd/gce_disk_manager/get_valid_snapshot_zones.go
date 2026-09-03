// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdGetValidSnapshotZones() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "get-valid-snapshot-zones -builder-name <builder-name> [-cache-key <cache-key>] [-project <project>] [-zones <zones>] [-max-cache-age <duration>] -log-level <log-level>",
		ShortDesc: "Print comma-separated GCP zones containing valid cache entries for a cache key.",
		LongDesc: "Finds all valid instant snapshots for a cache key across zones. " +
			"Prints comma-separated zone names to stdout if found, or prints nothing if no valid snapshot exists or an error occurs.",
		CommandRun: func() subcommands.CommandRun {
			c := &getValidSnapshotZonesRun{}
			c.Init()
			return c
		},
	}
}

type getValidSnapshotZonesRun struct {
	subcommands.CommandRunBase
	logLevel    logging.Level
	project     string
	zones       string
	cacheKey    string
	builderName string
	maxAge      time.Duration
}

func (c *getValidSnapshotZonesRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.project, "project", "", "GCP Project ID. Optional, defaults to current project from metadata.")
	c.Flags.StringVar(&c.zones, "zones", "", "Comma-separated list of GCE Zones to check. Optional, defaults to all zones.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to search cache entries for. Required.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to search cache entries for. Optional, defaults to builder-name.")
	c.Flags.DurationVar(&c.maxAge, "max-cache-age", 0, "Max cache age duration (e.g. 18h, 24h). Optional, defaults based on machine role.")
}

func (c *getValidSnapshotZonesRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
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
		logging.Errorf(ctx, "get-valid-snapshot-zones failed: %v", err)
		return 1
	}
	return 0
}

func (c *getValidSnapshotZonesRun) main(ctx context.Context, out io.Writer, cacheKey string) error {
	project := c.project
	var instanceName string
	if project == "" {
		vmDetails, err := getVMDetails(ctx)
		if err != nil {
			return fmt.Errorf("project not specified and unable to fetch VM metadata: %w", err)
		}
		project = vmDetails.ProjectID
		instanceName = vmDetails.InstanceName
	}

	var targetZones []string
	if c.zones != "" {
		for _, z := range strings.Split(c.zones, ",") {
			if trimmed := strings.TrimSpace(z); trimmed != "" {
				targetZones = append(targetZones, trimmed)
			}
		}
	}

	maxCacheAge := TryCacheMaxAge
	if c.maxAge > 0 {
		maxCacheAge = c.maxAge
	} else if isPostsubmit(ctx, instanceName) {
		maxCacheAge = CICacheMaxAge
	}

	zones, err := getValidSnapshotZones(ctx, project, targetZones, cacheKey, maxCacheAge)

	if err != nil {
		return err
	}

	if len(zones) > 0 {
		fmt.Fprintln(out, strings.Join(zones, ","))
	}
	return nil
}
