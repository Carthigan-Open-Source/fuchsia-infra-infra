// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/maruel/subcommands"

	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdPruneDiskPool() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "prune-disk-pool [-registry-path <path>] [-by-id-dir <path>] [-max-disks <n>] [-idle-ttl <dur>] [-max-lifetime <dur>] -log-level <log-level>",
		ShortDesc: "Prune expired or LRU cache disks from the attached VM pool.",
		LongDesc:  "Scans attached cache disks in by-id-dir, removes unattached disks from registry, and evicts expired or least-recently-used disks when the attached count exceeds max-disks.",
		CommandRun: func() subcommands.CommandRun {
			c := &pruneDiskPoolRun{}
			c.Init()
			return c
		},
	}
}

type pruneDiskPoolRun struct {
	subcommands.CommandRunBase
	logLevel     logging.Level
	registryPath string
	byIDDir      string
	maxDisks     int
	idleTTL      time.Duration
	maxLifetime  time.Duration
}

func (c *pruneDiskPoolRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.registryPath, "registry-path", DefaultLRURegistryPath, "Path to the LRU registry JSON file.")
	c.Flags.StringVar(&c.byIDDir, "by-id-dir", "/dev/disk/by-id", "Path to /dev/disk/by-id directory.")
	c.Flags.IntVar(&c.maxDisks, "max-disks", DefaultMaxPoolDisks, "Maximum number of warm disks to keep attached to the VM.")
	c.Flags.DurationVar(&c.idleTTL, "idle-ttl", DefaultPoolIdleTTL, "Maximum idle duration before a warm disk is considered expired.")
	c.Flags.DurationVar(&c.maxLifetime, "max-lifetime", DefaultPoolMaxLifetime, "Maximum lifetime before a warm disk is considered expired.")
}

func (c *pruneDiskPoolRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *pruneDiskPoolRun) main(ctx context.Context) error {
	if c.maxDisks < 0 {
		return fmt.Errorf("-max-disks must be non-negative, got %d", c.maxDisks)
	}

	now := time.Now().Unix()

	// Discover attached disks in /dev/disk/by-id.
	attachedDisks, err := discoverAttachedCacheDisks(c.byIDDir)
	if err != nil {
		return fmt.Errorf("discover attached cache disks: %w", err)
	}
	attachedSet := make(map[string]bool, len(attachedDisks))
	for _, d := range attachedDisks {
		attachedSet[d] = true
	}

	// Load existing registry.
	registry, err := loadPoolRegistry(c.registryPath)
	if err != nil {
		return fmt.Errorf("load pool registry: %w", err)
	}

	// Prune any disks from registry that are no longer physically attached.
	for name := range registry {
		if !attachedSet[name] {
			delete(registry, name)
		}
	}

	// Ensure any currently attached disk missing from registry has an entry
	// initialized with Timestamp: 0 so it is treated as least-recently used.
	for _, d := range attachedDisks {
		if _, ok := registry[d]; !ok {
			registry[d] = poolDiskEntry{
				DiskName:  d,
				Status:    "UNTRACKED",
				Timestamp: 0,
				MountedAt: 0,
			}
		}
	}

	disksToEvict := selectDisksToEvict(registry, c.maxDisks, c.idleTTL, c.maxLifetime, now)

	// Perform GCE detachment and deletion for evicted disks.
	if len(disksToEvict) > 0 {
		vmDetails, err := getVMDetails(ctx)
		if err != nil {
			return fmt.Errorf("unable to fetch VM details for disk eviction: %w", err)
		}
		for _, diskName := range disksToEvict {
			logging.Infof(ctx, "Evicting disk %s from VM pool...", diskName)
			mounted, err := isCacheDiskMounted(DefaultProcMountsPath, c.byIDDir, diskName)
			if err != nil {
				logging.Warningf(ctx, "Failed to check mount state for evicted disk %s: %v", diskName, err)
				continue
			}
			if mounted {
				if err := unmountCacheDisk(ctx, diskName); err != nil {
					logging.Warningf(ctx, "Failed to unmount evicted disk %s before detachment: %v", diskName, err)
					continue
				}
			}
			if err := detachDisk(ctx, *vmDetails, diskName); err != nil {
				logging.Warningf(ctx, "Failed to detach evicted disk %s: %v", diskName, err)
				continue
			}
			delete(registry, diskName)
			if err := deleteDisk(ctx, *vmDetails, diskName); err != nil {
				logging.Warningf(ctx, "Failed to delete evicted disk %s: %v", diskName, err)
			}
		}
	}

	// Save updated registry atomically.
	return savePoolRegistry(c.registryPath, registry)
}

func selectDisksToEvict(registry map[string]poolDiskEntry, maxDisks int, idleTTL, maxLifetime time.Duration, now int64) []string {
	var disksToEvict []string
	var validDisks []poolDiskEntry

	idleSecs := int64(idleTTL.Seconds())
	lifetimeSecs := int64(maxLifetime.Seconds())

	for name, entry := range registry {
		if entry.DiskName == "" {
			entry.DiskName = name
		}
		isExpired := false
		if entry.Timestamp == 0 {
			// Untracked or superseded disk: prioritize for eviction immediately.
			isExpired = true
		} else if idleSecs > 0 && (now-entry.Timestamp) > idleSecs {
			isExpired = true
		} else if lifetimeSecs > 0 && entry.MountedAt > 0 && (now-entry.MountedAt) > lifetimeSecs {
			isExpired = true
		}

		if isExpired {
			disksToEvict = append(disksToEvict, name)
		} else {
			validDisks = append(validDisks, entry)
		}
	}

	// Sort valid disks by Timestamp ascending (oldest/LRU first), breaking ties by DiskName.
	sort.Slice(validDisks, func(i, j int) bool {
		if validDisks[i].Timestamp != validDisks[j].Timestamp {
			return validDisks[i].Timestamp < validDisks[j].Timestamp
		}
		return validDisks[i].DiskName < validDisks[j].DiskName
	})

	if maxDisks >= 0 && len(validDisks) > maxDisks {
		numToEvict := len(validDisks) - maxDisks
		for i := 0; i < numToEvict; i++ {
			disksToEvict = append(disksToEvict, validDisks[i].DiskName)
		}
	}

	sort.Strings(disksToEvict)
	return disksToEvict
}
