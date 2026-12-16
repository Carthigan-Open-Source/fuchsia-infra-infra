// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
)

func cmdCleanup() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "cleanup [-disk-name <disk-name>] -log-level <log-level>",
		ShortDesc: "Cleanup the shared cache.",
		LongDesc:  "Cleanup the shared cache.",
		CommandRun: func() subcommands.CommandRun {
			c := &cleanupRun{}
			c.Init()
			return c
		},
	}
}

type cleanupRun struct {
	subcommands.CommandRunBase
	logLevel logging.Level
	diskName string
}

func (c *cleanupRun) Init() {
	c.Flags.Var(&c.logLevel, "log-level", "Logging level. Can be debug, info, warning, or error.")
	c.Flags.StringVar(&c.diskName, "disk-name", "", "Specific cache disk name to detach and delete. Optional, defaults to the mounted or newest leftover cache disk.")
}

func (c *cleanupRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	ctx := context.Background()
	ctx = logging.SetLevel(ctx, c.logLevel)
	ctx = gologger.StdConfig.Use(ctx)

	if err := c.main(ctx); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

var errNoCleanupTargetDisk = errors.New("no active or leftover cache disk attached")

func (c *cleanupRun) main(ctx context.Context) error {
	diskName, err := selectCleanupTargetDisk(DefaultProcMountsPath, "/dev/disk/by-id", DefaultLRURegistryPath, c.diskName)
	if err != nil {
		if errors.Is(err, errNoCleanupTargetDisk) {
			logging.Infof(ctx, "No active or leftover cache disk attached to the VM. Nothing to clean up.")
			return nil
		}
		return fmt.Errorf("unable to get disk name: %w", err)
	}

	mounted, err := isCacheDiskMounted(DefaultProcMountsPath, "/dev/disk/by-id", diskName)
	if err != nil {
		return fmt.Errorf("unable to check mount state for disk %s: %w", diskName, err)
	}
	if mounted {
		if err := unmountCacheDisk(ctx, diskName); err != nil {
			return fmt.Errorf("unable to unmount disk %s before detachment: %w", diskName, err)
		}
	}

	vmDetails, err := getVMDetails(ctx)
	if err != nil {
		return fmt.Errorf("unable to fetch VM metadata: %w", err)
	}

	if err = detachDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("unable to detach the disk: %w", err)
	}
	if err = deleteDisk(ctx, *vmDetails, diskName); err != nil {
		return fmt.Errorf("unable to delete the disk: %w", err)
	}

	logging.Infof(ctx, "Disk %s cleaned up successfully.", diskName)
	return nil
}

// selectCleanupTargetDisk chooses which cache disk cleanup should tear down:
//   - If explicitDiskName is provided, it is validated and returned directly.
//   - Otherwise, if a cache disk is currently mounted at DefaultSharedCacheMountPoint
//     ("/mnt/shared-cache"), that active disk is returned (even if previously recorded
//     in the pool registry, e.g., when cleaning up a failed sticky-reuse build).
//   - Otherwise, /dev/disk/by-id is scanned from newest to oldest, skipping warm pool
//     disks tracked as clean ("SUCCESS" with Timestamp > 0) in registryPath so default
//     cleanup does not delete healthy preserved pool disks.
func selectCleanupTargetDisk(mountsFile, byIDDir, registryPath, explicitDiskName string) (string, error) {
	if explicitDiskName != "" {
		if err := validateCacheDiskName(explicitDiskName); err != nil {
			return "", err
		}
		return explicitDiskName, nil
	}

	mountedDisk, err := getMountedCacheDiskName(mountsFile, byIDDir, DefaultSharedCacheMountPoint)
	if err != nil {
		return "", err
	}
	if mountedDisk != "" {
		return mountedDisk, nil
	}

	files, err := os.ReadDir(byIDDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", errNoCleanupTargetDisk
		}
		return "", fmt.Errorf("unable to read %s: %w", byIDDir, err)
	}
	registry, err := loadPoolRegistry(registryPath)
	if err != nil {
		return "", fmt.Errorf("load pool registry: %w", err)
	}

	for _, file := range slices.Backward(files) {
		name := file.Name()
		if !strings.HasPrefix(name, "google-cache-disk-") || strings.Contains(name, "-part") {
			continue
		}
		diskName := strings.TrimPrefix(name, "google-")
		if entry, ok := registry[diskName]; ok && entry.Status == "SUCCESS" && entry.Timestamp > 0 {
			continue
		}
		return diskName, nil
	}

	return "", errNoCleanupTargetDisk
}
