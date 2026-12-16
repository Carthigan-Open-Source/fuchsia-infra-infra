// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/maruel/subcommands"

	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdRecordDisk() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "record-disk -disk-name <name> [-builder-name <builder>] [-cache-key <key>] [-build-id <id>] [-mounted-at <unix-sec>] [-registry-path <path>] -log-level <log-level>",
		ShortDesc: "Record an active cache disk in the LRU pool registry.",
		LongDesc:  "Updates or creates a cache disk record in the pool registry with the current timestamp and builder metadata.",
		CommandRun: func() subcommands.CommandRun {
			c := &recordDiskRun{}
			c.Init()
			return c
		},
	}
}

type recordDiskRun struct {
	subcommands.CommandRunBase
	logLevel     logging.Level
	registryPath string
	diskName     string
	builderName  string
	cacheKey     string
	buildID      string
	mountedAt    int64
}

func (c *recordDiskRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.registryPath, "registry-path", DefaultLRURegistryPath, "Path to the LRU registry JSON file.")
	c.Flags.StringVar(&c.diskName, "disk-name", "", "Disk name to register/update in the pool.")
	c.Flags.StringVar(&c.builderName, "builder-name", "", "Builder name associated with disk.")
	c.Flags.StringVar(&c.cacheKey, "cache-key", "", "Cache key associated with disk.")
	c.Flags.StringVar(&c.buildID, "build-id", "", "Buildbucket build ID associated with disk.")
	c.Flags.Int64Var(&c.mountedAt, "mounted-at", 0, "Unix timestamp in seconds when disk was first provisioned.")
}

func (c *recordDiskRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *recordDiskRun) main(ctx context.Context) error {
	if c.diskName == "" {
		return fmt.Errorf("-disk-name is required")
	}

	now := time.Now().Unix()
	registry, err := loadPoolRegistry(c.registryPath)
	if err != nil {
		return fmt.Errorf("load pool registry: %w", err)
	}

	key := c.cacheKey
	if key == "" {
		key = c.builderName
	}

	// Supersede older disk with same cache key if different disk name
	// by setting its Timestamp to 0, ensuring it is prioritized for eviction.
	if key != "" {
		for name, entry := range registry {
			entryKey := entry.CacheKey
			if entryKey == "" {
				entryKey = entry.Builder
			}
			if entryKey == key && name != c.diskName {
				entry.Timestamp = 0
				entry.Status = "SUPERSEDED"
				registry[name] = entry
			}
		}
	}

	mountedAt := c.mountedAt
	if mountedAt <= 0 {
		if existing, ok := registry[c.diskName]; ok && existing.MountedAt > 0 {
			mountedAt = existing.MountedAt
		} else {
			mountedAt = now
		}
	}

	registry[c.diskName] = poolDiskEntry{
		Builder:   c.builderName,
		CacheKey:  key,
		BuildID:   c.buildID,
		DiskName:  c.diskName,
		Status:    "SUCCESS",
		Timestamp: now,
		MountedAt: mountedAt,
	}

	return savePoolRegistry(c.registryPath, registry)
}
