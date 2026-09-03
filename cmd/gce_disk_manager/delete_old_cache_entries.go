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
		UsageLine: "delete-old-cache-entries [-projects <projects>] [-zones <zones>] [-builder-name <builder-name>] [-cache-key <cache-key>] [-max-retained-generations <n>] -log-level <log-level>",
		ShortDesc: "Delete old cache entries by deleting their source disks.",
		LongDesc: "Delete old cache entries by deleting their source disks. Keeps only the latest snapshot for each cache key per zone. " +
			"If projects is not specified, it defaults to the current project and zone detected from GCE metadata. " +
			"If builder-name or cache-key is specified, only snapshots for that key are cleaned up.",
		CommandRun: func() subcommands.CommandRun {
			c := &deleteOldCacheEntriesRun{}
			c.Init()
			return c
		},
	}
}

type deleteOldCacheEntriesRun struct {
	subcommands.CommandRunBase
	logLevel               logging.Level
	projects               string
	zones                  string
	cacheKey               string
	builderName            string
	maxRetainedGenerations int
}

func (c *deleteOldCacheEntriesRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.projects, "projects", "", "Comma-separated list of GCP Project IDs. Optional, defaults to current project.")
	c.Flags.StringVar(&c.zones, "zones", "", "Comma-separated list of GCE Zones to check. Optional, defaults to current zone if projects is empty, or all zones if projects is specified.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name to clean up cache entries for. Optional, cleans up all builders if empty.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key to clean up cache entries for. Optional, cleans up all entries if empty.")
	c.Flags.IntVar(&c.maxRetainedGenerations, "max-retained-generations", DefaultMaxRetainedGenerations, "Maximum number of source disk generations to retain per cache key in a zone.")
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
	var targetProjects []string
	var targetZones []string

	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	if !isPostsubmit(ctx, vmDetails.InstanceName) {
		logging.Warningf(ctx, "Skipping delete-old-cache-entries: VM instance %q is not a postsubmit (CI) machine", vmDetails.InstanceName)
		return nil
	}

	if c.projects == "" {
		targetProjects = []string{vmDetails.ProjectID}
		logging.Infof(ctx, "Defaulting to current project %s from metadata", vmDetails.ProjectID)
		if c.zones == "" {
			targetZones = []string{vmDetails.Zone}
			logging.Infof(ctx, "Defaulting to current zone %s from metadata", vmDetails.Zone)
		}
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

	keyFilters := getKeyFilters(c.cacheKey, c.builderName)

	for _, project := range targetProjects {
		logging.Infof(ctx, "Cleaning up project: %s", project)
		for _, kf := range keyFilters {
			if c.builderName != "" && c.cacheKey == "" {
				logging.Infof(ctx, "Cleaning up cache entries in project %s for builder: %s (key: %s)", project, c.builderName, kf)
			} else if c.builderName != "" && c.cacheKey != "" {
				logging.Infof(ctx, "Cleaning up cache entries in project %s for builder: %s with cache key: %s", project, c.builderName, kf)
			} else if kf != "" {
				logging.Infof(ctx, "Cleaning up cache entries in project %s for key: %s", project, kf)
			}
			if err := deleteOldCacheEntries(ctx, project, targetZones, kf, c.maxRetainedGenerations); err != nil {
				logging.Errorf(ctx, "Failed to cleanup project %s for filter %q: %v", project, kf, err)
			}
		}
	}

	return nil
}

// getKeyFilters resolves the cache key filters to clean up.
// When cacheKey is specified, it strictly targets only that key without falling back to builderName.
// If cacheKey is omitted but builderName is provided, it targets builderName.
// If neither is specified, it returns an empty string filter to clean up all entries.
func getKeyFilters(cacheKey, builderName string) []string {
	if cacheKey != "" {
		return []string{cacheKey}
	}
	if builderName != "" {
		return []string{builderName}
	}
	return []string{""}
}
