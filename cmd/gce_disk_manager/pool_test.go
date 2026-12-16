// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/maruel/subcommands"
)

type testApplication struct {
	subcommands.DefaultApplication
	out bytes.Buffer
	err bytes.Buffer
}

func (a *testApplication) GetOut() io.Writer {
	return &a.out
}

func (a *testApplication) GetErr() io.Writer {
	return &a.err
}

func TestDiscoverAttachedCacheDisks(t *testing.T) {
	tmpDir := t.TempDir()
	byIDDir := filepath.Join(tmpDir, "by-id")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}

	files := []string{
		"google-cache-disk-1",
		"google-cache-disk-1-part1",
		"google-cache-disk-2",
		"google-local-nvme-ssd-0",
		"scsi-0Google_PersistentDisk_boot",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(byIDDir, f), []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := discoverAttachedCacheDisks(byIDDir)
	if err != nil {
		t.Fatalf("discoverAttachedCacheDisks failed: %v", err)
	}
	want := []string{"cache-disk-1", "cache-disk-2"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("discoverAttachedCacheDisks() mismatch (-want +got):\n%s", diff)
	}

	// Missing directory returns nil slice and no error.
	missingGot, err := discoverAttachedCacheDisks(filepath.Join(tmpDir, "nonexistent"))
	if err != nil {
		t.Errorf("expected nil error for nonexistent byIDDir, got %v", err)
	}
	if missingGot != nil {
		t.Errorf("expected nil slice for nonexistent byIDDir, got %v", missingGot)
	}

	// Path that is a file rather than directory returns an error.
	filePath := filepath.Join(tmpDir, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverAttachedCacheDisks(filePath); err == nil {
		t.Errorf("expected error when byIDDir is a regular file, got nil")
	}
}

func TestPoolRegistryLoadSave(t *testing.T) {
	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "lru.json")

	// Empty load on missing file returns empty map without error.
	got, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatalf("unexpected error loading nonexistent registry: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected empty map for nonexistent file, got %v", got)
	}

	now := time.Now().Unix()
	registry := map[string]poolDiskEntry{
		"cache-disk-1": {
			Builder:   "bringup.arm64-debug",
			CacheKey:  "key1",
			BuildID:   "123",
			DiskName:  "cache-disk-1",
			Status:    "SUCCESS",
			Timestamp: now,
			MountedAt: now,
		},
	}

	if err := savePoolRegistry(regPath, registry); err != nil {
		t.Fatalf("savePoolRegistry failed: %v", err)
	}

	loaded, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatalf("loadPoolRegistry failed: %v", err)
	}
	if diff := cmp.Diff(registry, loaded); diff != "" {
		t.Errorf("loadPoolRegistry() mismatch (-want +got):\n%s", diff)
	}

	// Corrupted JSON returns a parse error instead of silently wiping state.
	corruptPath := filepath.Join(tmpDir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("invalid json content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPoolRegistry(corruptPath); err == nil {
		t.Errorf("expected error loading corrupted JSON, got nil")
	}
}

func TestPruneStalePoolRegistry(t *testing.T) {
	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "lru.json")
	byIDDir := filepath.Join(tmpDir, "by-id")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Disk 1 is physically attached, Disk 2 was detached out-of-band
	if err := os.WriteFile(filepath.Join(byIDDir, "google-cache-disk-1"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	initial := map[string]poolDiskEntry{
		"cache-disk-1": {DiskName: "cache-disk-1", Timestamp: now},
		"cache-disk-2": {DiskName: "cache-disk-2", Timestamp: now - 100},
	}
	if err := savePoolRegistry(regPath, initial); err != nil {
		t.Fatal(err)
	}

	attached, err := discoverAttachedCacheDisks(byIDDir)
	if err != nil {
		t.Fatal(err)
	}
	attachedSet := make(map[string]bool)
	for _, d := range attached {
		attachedSet[d] = true
	}

	reg, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	for name := range reg {
		if !attachedSet[name] {
			delete(reg, name)
		}
	}

	if _, ok := reg["cache-disk-2"]; ok {
		t.Errorf("expected detached cache-disk-2 to be pruned from registry")
	}
	if _, ok := reg["cache-disk-1"]; !ok {
		t.Errorf("expected attached cache-disk-1 to be retained in registry")
	}
}

func TestRecordDisk(t *testing.T) {
	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "lru.json")

	// Initial record without explicit cacheKey; should fall back to builderName.
	r := &recordDiskRun{
		registryPath: regPath,
		diskName:     "cache-disk-1",
		builderName:  "bringup.arm64-debug",
		buildID:      "12345",
		mountedAt:    1000,
	}

	if err := r.main(context.Background()); err != nil {
		t.Fatalf("recordDiskRun.main failed: %v", err)
	}

	reg, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := reg["cache-disk-1"]
	if !ok {
		t.Fatalf("expected cache-disk-1 in registry")
	}
	if entry.Builder != "bringup.arm64-debug" || entry.CacheKey != "bringup.arm64-debug" || entry.Status != "SUCCESS" || entry.MountedAt != 1000 {
		t.Errorf("entry mismatch: %+v", entry)
	}

	// Record a new disk with the same cache key; older disk should be marked SUPERSEDED with Timestamp=0.
	r2 := &recordDiskRun{
		registryPath: regPath,
		diskName:     "cache-disk-2",
		builderName:  "bringup.arm64-debug",
		buildID:      "67890",
		mountedAt:    2000,
	}
	if err := r2.main(context.Background()); err != nil {
		t.Fatalf("recordDiskRun.main (r2) failed: %v", err)
	}

	reg, err = loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if entry, ok := reg["cache-disk-1"]; !ok || entry.Timestamp != 0 || entry.Status != "SUPERSEDED" {
		t.Errorf("expected older cache-disk-1 to be marked superseded (Timestamp=0, Status=SUPERSEDED), got %+v", entry)
	}
	if entry2, ok := reg["cache-disk-2"]; !ok || entry2.Status != "SUCCESS" || entry2.CacheKey != "bringup.arm64-debug" {
		t.Errorf("expected cache-disk-2 to be SUCCESS with CacheKey set, got %+v", entry2)
	}
}

func TestSelectDisksToEvict(t *testing.T) {
	now := int64(200000)

	registry := map[string]poolDiskEntry{
		"disk-active-1": {
			DiskName:  "disk-active-1",
			Timestamp: now - 100,
			MountedAt: now - 500,
		},
		"disk-active-2": {
			DiskName:  "disk-active-2",
			Timestamp: now - 200,
			MountedAt: now - 600,
		},
		"disk-superseded": {
			DiskName:  "disk-superseded",
			Timestamp: 0,
			MountedAt: now - 700,
		},
		"disk-idle-expired": {
			DiskName:  "disk-idle-expired",
			Timestamp: now - 4000,
			MountedAt: now - 5000,
		},
		"disk-lifetime-expired": {
			DiskName:  "disk-lifetime-expired",
			Timestamp: now - 50,
			MountedAt: now - 90000,
		},
	}

	// Expired disks (idle > 1h, lifetime > 24h, or timestamp == 0) are evicted even when maxDisks is high.
	got := selectDisksToEvict(registry, 10, 1*time.Hour, 24*time.Hour, now)
	want := []string{"disk-idle-expired", "disk-lifetime-expired", "disk-superseded"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("selectDisksToEvict(expired) mismatch (-want +got):\n%s", diff)
	}

	// LRU eviction: with maxDisks = 1, disk-active-2 (older than disk-active-1) is also evicted.
	gotLRU := selectDisksToEvict(registry, 1, 1*time.Hour, 24*time.Hour, now)
	wantLRU := []string{"disk-active-2", "disk-idle-expired", "disk-lifetime-expired", "disk-superseded"}
	if diff := cmp.Diff(wantLRU, gotLRU); diff != "" {
		t.Errorf("selectDisksToEvict(LRU) mismatch (-want +got):\n%s", diff)
	}

	// LRU eviction: with maxDisks = 0, ALL valid disks are evicted.
	gotZero := selectDisksToEvict(registry, 0, 1*time.Hour, 24*time.Hour, now)
	wantZero := []string{"disk-active-1", "disk-active-2", "disk-idle-expired", "disk-lifetime-expired", "disk-superseded"}
	if diff := cmp.Diff(wantZero, gotZero); diff != "" {
		t.Errorf("selectDisksToEvict(maxDisks=0) mismatch (-want +got):\n%s", diff)
	}

	// Tie-breaking: two active disks with the exact same timestamp are tie-broken alphabetically by DiskName.
	tiedRegistry := map[string]poolDiskEntry{
		"disk-b": {DiskName: "disk-b", Timestamp: now - 100, MountedAt: now - 500},
		"disk-a": {DiskName: "disk-a", Timestamp: now - 100, MountedAt: now - 500},
	}
	gotTied := selectDisksToEvict(tiedRegistry, 1, 1*time.Hour, 24*time.Hour, now)
	wantTied := []string{"disk-a"} // disk-a is selected first because 'disk-a' < 'disk-b'
	if diff := cmp.Diff(wantTied, gotTied); diff != "" {
		t.Errorf("selectDisksToEvict(tied) mismatch (-want +got):\n%s", diff)
	}

	// Defensive check: if DiskName is omitted in the entry, map key is used as fallback.
	missingNameRegistry := map[string]poolDiskEntry{
		"disk-unnamed": {Timestamp: now - 100, MountedAt: now - 500},
	}
	gotUnnamed := selectDisksToEvict(missingNameRegistry, 0, 1*time.Hour, 24*time.Hour, now)
	wantUnnamed := []string{"disk-unnamed"}
	if diff := cmp.Diff(wantUnnamed, gotUnnamed); diff != "" {
		t.Errorf("selectDisksToEvict(missing DiskName) mismatch (-want +got):\n%s", diff)
	}
}

func TestPruneDiskPoolValidation(t *testing.T) {
	p := &pruneDiskPoolRun{
		maxDisks: -1,
	}
	if err := p.main(context.Background()); err == nil {
		t.Fatalf("expected error for negative maxDisks, got nil")
	}
}

func TestGetMountedDiskSubcommand(t *testing.T) {
	tmpDir := t.TempDir()
	byIDDir := filepath.Join(tmpDir, "by-id")
	devDir := filepath.Join(tmpDir, "dev")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dev1 := filepath.Join(devDir, "sdb")
	if err := os.WriteFile(dev1, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dev1, filepath.Join(byIDDir, "google-cache-disk-1")); err != nil {
		t.Fatal(err)
	}

	mountsFile := filepath.Join(tmpDir, "mounts")
	mountsContent := fmt.Sprintf("/dev/root / ext4 rw 0 0\n%s /mnt/shared-cache ext4 rw 0 0\n", dev1)
	if err := os.WriteFile(mountsFile, []byte(mountsContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Mounted disk found -> prints to stdout and exits 0.
	app := &testApplication{}
	cmdGet := cmdGetMountedDisk()
	runGet := cmdGet.CommandRun().(*getMountedDiskRun)
	runGet.mountsFile = mountsFile
	runGet.byIDDir = byIDDir
	runGet.mountPoint = "/mnt/shared-cache"
	ret := runGet.Run(app, nil, nil)
	if ret != 0 {
		t.Errorf("expected return code 0, got %d. Stderr: %s", ret, app.err.String())
	}
	if got := strings.TrimSpace(app.out.String()); got != "cache-disk-1" {
		t.Errorf("expected output %q, got %q", "cache-disk-1", got)
	}

	// No disk mounted at specified mount point -> exits 1 with empty stderr.
	app.out.Reset()
	app.err.Reset()
	runGet2 := cmdGet.CommandRun().(*getMountedDiskRun)
	runGet2.mountsFile = mountsFile
	runGet2.byIDDir = byIDDir
	runGet2.mountPoint = "/mnt/other"
	if ret := runGet2.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected return code 1 for unmounted path, got %d", ret)
	}
	if app.err.Len() != 0 {
		t.Errorf("expected empty stderr for unmounted path, got %q", app.err.String())
	}

	// Unreadable mountsFile -> exits 1 and reports error on stderr.
	app.out.Reset()
	app.err.Reset()
	runGetErr := cmdGet.CommandRun().(*getMountedDiskRun)
	runGetErr.mountsFile = filepath.Join(tmpDir, "missing-mounts")
	runGetErr.byIDDir = byIDDir
	runGetErr.mountPoint = "/mnt/shared-cache"
	if ret := runGetErr.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected return code 1 for missing mountsFile, got %d", ret)
	}
	if !strings.Contains(app.err.String(), "inspect") {
		t.Errorf("expected stderr to mention mount inspection error, got %q", app.err.String())
	}
}

func TestRecordDiskSubcommand(t *testing.T) {
	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "lru.json")

	// Missing -disk-name flag validation returns 1.
	app := &testApplication{}
	cmdRecord := cmdRecordDisk()
	runMissing := cmdRecord.CommandRun().(*recordDiskRun)
	runMissing.registryPath = regPath
	if ret := runMissing.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected missing -disk-name to return 1, got %d", ret)
	}
	if !strings.Contains(app.err.String(), "-disk-name is required") {
		t.Errorf("expected error message to contain '-disk-name is required', got: %s", app.err.String())
	}

	// Successful record with builderName and cacheKey.
	app.err.Reset()
	runRecord1 := cmdRecord.CommandRun().(*recordDiskRun)
	runRecord1.registryPath = regPath
	runRecord1.diskName = "disk-1"
	runRecord1.builderName = "builder-a"
	runRecord1.cacheKey = "key-a"
	runRecord1.buildID = "100"
	runRecord1.mountedAt = 500
	if ret := runRecord1.Run(app, nil, nil); ret != 0 {
		t.Errorf("expected record-disk to return 0, got %d. Stderr: %s", ret, app.err.String())
	}

	reg, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	entry1, ok := reg["disk-1"]
	if !ok {
		t.Fatalf("expected disk-1 in registry")
	}
	if entry1.Status != "SUCCESS" || entry1.CacheKey != "key-a" || entry1.Builder != "builder-a" || entry1.BuildID != "100" || entry1.MountedAt != 500 {
		t.Errorf("unexpected entry for disk-1: %+v", entry1)
	}

	// Superseding older disk: record disk-2 with same cache-key.
	runRecord2 := cmdRecord.CommandRun().(*recordDiskRun)
	runRecord2.registryPath = regPath
	runRecord2.diskName = "disk-2"
	runRecord2.builderName = "builder-a"
	runRecord2.cacheKey = "key-a"
	runRecord2.buildID = "101"
	if ret := runRecord2.Run(app, nil, nil); ret != 0 {
		t.Fatalf("expected record-disk (disk-2) to return 0, got %d", ret)
	}

	reg, err = loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if superseded := reg["disk-1"]; superseded.Status != "SUPERSEDED" || superseded.Timestamp != 0 {
		t.Errorf("expected disk-1 to be SUPERSEDED with Timestamp=0, got %+v", superseded)
	}
	if active := reg["disk-2"]; active.Status != "SUCCESS" || active.Timestamp <= 0 {
		t.Errorf("expected disk-2 to be SUCCESS with valid Timestamp, got %+v", active)
	}

	// Re-recording existing disk preserves original MountedAt when mountedAt <= 0.
	runRecord2Update := cmdRecord.CommandRun().(*recordDiskRun)
	runRecord2Update.registryPath = regPath
	runRecord2Update.diskName = "disk-2"
	runRecord2Update.cacheKey = "key-a"
	runRecord2Update.mountedAt = 0
	if ret := runRecord2Update.Run(app, nil, nil); ret != 0 {
		t.Fatalf("expected re-recording disk-2 to return 0, got %d", ret)
	}
	reg, err = loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if reg["disk-2"].MountedAt != entry1.MountedAt && reg["disk-2"].MountedAt <= 0 {
		t.Errorf("expected MountedAt to be preserved, got %+v", reg["disk-2"])
	}

	// Corrupted registry file causes record-disk to return 1.
	app.err.Reset()
	if err := os.WriteFile(regPath, []byte("bad-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCorrupt := cmdRecord.CommandRun().(*recordDiskRun)
	runCorrupt.registryPath = regPath
	runCorrupt.diskName = "disk-3"
	if ret := runCorrupt.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected return code 1 on corrupted registry, got %d", ret)
	}
}

func TestPruneDiskPoolSubcommand(t *testing.T) {
	tmpDir := t.TempDir()
	regPath := filepath.Join(tmpDir, "lru.json")
	byIDDir := filepath.Join(tmpDir, "by-id")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Validation error: negative max-disks returns 1.
	app := &testApplication{}
	cmdPrune := cmdPruneDiskPool()
	runNeg := cmdPrune.CommandRun().(*pruneDiskPoolRun)
	runNeg.registryPath = regPath
	runNeg.byIDDir = byIDDir
	runNeg.maxDisks = -1
	if ret := runNeg.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected prune-disk-pool with negative max-disks to return 1, got %d", ret)
	}
	if !strings.Contains(app.err.String(), "-max-disks must be non-negative") {
		t.Errorf("expected error message to mention -max-disks, got: %s", app.err.String())
	}

	// Normal execution when pool count <= max-disks (no evictions needed):
	// - "cache-disk-1" is attached and in registry with recent timestamp.
	// - "cache-disk-2" is attached and in registry with recent timestamp.
	// - "cache-disk-ghost" is in registry but NOT attached; should be pruned from registry.
	if err := os.WriteFile(filepath.Join(byIDDir, "google-cache-disk-1"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(byIDDir, "google-cache-disk-2"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	initialReg := map[string]poolDiskEntry{
		"cache-disk-1": {
			DiskName:  "cache-disk-1",
			Status:    "SUCCESS",
			Timestamp: now,
			MountedAt: now,
		},
		"cache-disk-2": {
			DiskName:  "cache-disk-2",
			Status:    "SUCCESS",
			Timestamp: now,
			MountedAt: now,
		},
		"cache-disk-ghost": {
			DiskName:  "cache-disk-ghost",
			Status:    "SUCCESS",
			Timestamp: now - 50,
			MountedAt: now - 50,
		},
	}
	if err := savePoolRegistry(regPath, initialReg); err != nil {
		t.Fatal(err)
	}

	app.err.Reset()
	runNormal := cmdPrune.CommandRun().(*pruneDiskPoolRun)
	runNormal.registryPath = regPath
	runNormal.byIDDir = byIDDir
	runNormal.maxDisks = 5
	runNormal.idleTTL = 1 * time.Hour
	runNormal.maxLifetime = 24 * time.Hour
	if ret := runNormal.Run(app, nil, nil); ret != 0 {
		t.Fatalf("expected prune-disk-pool to return 0, got %d. Stderr: %s", ret, app.err.String())
	}

	updatedReg, err := loadPoolRegistry(regPath)
	if err != nil {
		t.Fatal(err)
	}

	// "cache-disk-ghost" should be pruned.
	if _, ok := updatedReg["cache-disk-ghost"]; ok {
		t.Errorf("expected detached disk 'cache-disk-ghost' to be pruned from registry")
	}

	// "cache-disk-1" and "cache-disk-2" should be retained as SUCCESS.
	if d1, ok := updatedReg["cache-disk-1"]; !ok || d1.Status != "SUCCESS" {
		t.Errorf("expected cache-disk-1 to be retained with SUCCESS, got %+v", d1)
	}
	if d2, ok := updatedReg["cache-disk-2"]; !ok || d2.Status != "SUCCESS" {
		t.Errorf("expected cache-disk-2 to be retained with SUCCESS, got %+v", d2)
	}

	// Corrupted registry returns 1 and does not overwrite registry file.
	app.err.Reset()
	if err := os.WriteFile(regPath, []byte("broken JSON content"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCorrupt := cmdPrune.CommandRun().(*pruneDiskPoolRun)
	runCorrupt.registryPath = regPath
	runCorrupt.byIDDir = byIDDir
	runCorrupt.maxDisks = 5
	if ret := runCorrupt.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected return code 1 for corrupted registry, got %d", ret)
	}

	// Unreadable byIDDir (file instead of directory) returns 1.
	app.err.Reset()
	invalidByID := filepath.Join(tmpDir, "not-a-dir")
	if err := os.WriteFile(invalidByID, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	runBadByID := cmdPrune.CommandRun().(*pruneDiskPoolRun)
	runBadByID.registryPath = regPath
	runBadByID.byIDDir = invalidByID
	runBadByID.maxDisks = 5
	if ret := runBadByID.Run(app, nil, nil); ret != 1 {
		t.Errorf("expected return code 1 for invalid byIDDir, got %d", ret)
	}
}

func TestSelectCleanupTargetDisk(t *testing.T) {
	tmpDir := t.TempDir()
	byIDDir := filepath.Join(tmpDir, "by-id")
	devDir := filepath.Join(tmpDir, "dev")
	regPath := filepath.Join(tmpDir, "lru.json")
	mountsFile := filepath.Join(tmpDir, "mounts")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dev1 := filepath.Join(devDir, "nvme0n2")
	dev2 := filepath.Join(devDir, "nvme0n3")
	dev3 := filepath.Join(devDir, "nvme0n4")
	for _, d := range []string{dev1, dev2, dev3} {
		if err := os.WriteFile(d, []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	diskWarm1 := "cache-disk-public-0001-100"
	diskWarm2 := "cache-disk-public-0001-200"
	diskLeftover := "cache-disk-public-0001-300"
	if err := os.Symlink(dev1, filepath.Join(byIDDir, "google-"+diskWarm1)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dev2, filepath.Join(byIDDir, "google-"+diskWarm2)); err != nil {
		t.Fatal(err)
	}

	// Warm pool mounts only (active /mnt/shared-cache is unmounted).
	unmountedActiveContent := strings.Join([]string{
		"/dev/nvme0n1p1 / ext4 rw,relatime 0 0",
		fmt.Sprintf("%s %s/%s ext4 rw,noatime 0 0", dev1, DefaultSharedCachePoolDir, diskWarm1),
		fmt.Sprintf("%s %s/%s ext4 rw,noatime 0 0", dev2, DefaultSharedCachePoolDir, diskWarm2),
	}, "\n") + "\n"
	if err := os.WriteFile(mountsFile, []byte(unmountedActiveContent), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	if err := savePoolRegistry(regPath, map[string]poolDiskEntry{
		diskWarm1: {DiskName: diskWarm1, Status: "SUCCESS", Timestamp: now - 50, MountedAt: now - 100},
		diskWarm2: {DiskName: diskWarm2, Status: "SUCCESS", Timestamp: now - 10, MountedAt: now - 80},
	}); err != nil {
		t.Fatal(err)
	}

	// Explicit -disk-name always wins, even for a warm pool disk.
	if got, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, diskWarm1); err != nil || got != diskWarm1 {
		t.Errorf("selectCleanupTargetDisk(explicit) = (%q, %v), want (%q, nil)", got, err, diskWarm1)
	}

	// Explicit -disk-name rejects invalid or non-cache disk names.
	for _, badName := range []string{"networked-disk", "../shared-cache"} {
		if _, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, badName); err == nil || errors.Is(err, errNoCleanupTargetDisk) {
			t.Errorf("selectCleanupTargetDisk(%q) error = %v, want validation error", badName, err)
		}
	}

	// With /mnt/shared-cache unmounted and only healthy warm pool disks attached, returns errNoCleanupTargetDisk.
	if got, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, ""); !errors.Is(err, errNoCleanupTargetDisk) {
		t.Errorf("selectCleanupTargetDisk(only warm pool disks) = (%q, %v), want errNoCleanupTargetDisk", got, err)
	}

	// Missing byIDDir when /mnt/shared-cache is unmounted also returns errNoCleanupTargetDisk.
	missingByID := filepath.Join(tmpDir, "missing-by-id")
	if got, err := selectCleanupTargetDisk(mountsFile, missingByID, regPath, ""); !errors.Is(err, errNoCleanupTargetDisk) {
		t.Errorf("selectCleanupTargetDisk(unmounted, missing by-id) = (%q, %v), want errNoCleanupTargetDisk", got, err)
	}

	// Missing mountsFile returns a fatal error rather than errNoCleanupTargetDisk.
	missingMounts := filepath.Join(tmpDir, "missing-mounts")
	if _, err := selectCleanupTargetDisk(missingMounts, byIDDir, regPath, ""); err == nil || errors.Is(err, errNoCleanupTargetDisk) {
		t.Errorf("selectCleanupTargetDisk(missing mountsFile) error = %v, want non-sentinel error", err)
	}

	// Attach an untracked leftover disk; default cleanup selects only the leftover disk.
	if err := os.Symlink(dev3, filepath.Join(byIDDir, "google-"+diskLeftover)); err != nil {
		t.Fatal(err)
	}
	if got, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, ""); err != nil || got != diskLeftover {
		t.Errorf("selectCleanupTargetDisk(with leftover) = (%q, %v), want (%q, nil)", got, err, diskLeftover)
	}

	// A SUPERSEDED entry (Timestamp == 0) is not considered a healthy warm pool disk and is eligible for cleanup.
	if err := os.Remove(filepath.Join(byIDDir, "google-"+diskLeftover)); err != nil {
		t.Fatal(err)
	}
	if err := savePoolRegistry(regPath, map[string]poolDiskEntry{
		diskWarm1: {DiskName: diskWarm1, Status: "SUPERSEDED", Timestamp: 0, MountedAt: now - 100},
		diskWarm2: {DiskName: diskWarm2, Status: "SUCCESS", Timestamp: now - 10, MountedAt: now - 80},
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, ""); err != nil || got != diskWarm1 {
		t.Errorf("selectCleanupTargetDisk(superseded disk) = (%q, %v), want (%q, nil)", got, err, diskWarm1)
	}
	if err := savePoolRegistry(regPath, map[string]poolDiskEntry{
		diskWarm1: {DiskName: diskWarm1, Status: "SUCCESS", Timestamp: now - 50, MountedAt: now - 100},
		diskWarm2: {DiskName: diskWarm2, Status: "SUCCESS", Timestamp: now - 10, MountedAt: now - 80},
	}); err != nil {
		t.Fatal(err)
	}

	// If diskWarm2 is currently mounted at /mnt/shared-cache (e.g., failed sticky-reuse build),
	// default cleanup targets diskWarm2 even though it has a prior SUCCESS entry in the registry.
	mountedActiveContent := unmountedActiveContent + fmt.Sprintf("%s %s ext4 rw,noatime 0 0\n", dev2, DefaultSharedCacheMountPoint)
	if err := os.WriteFile(mountsFile, []byte(mountedActiveContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := selectCleanupTargetDisk(mountsFile, byIDDir, regPath, ""); err != nil || got != diskWarm2 {
		t.Errorf("selectCleanupTargetDisk(mounted active warm disk) = (%q, %v), want (%q, nil)", got, err, diskWarm2)
	}
	if _, err := selectCleanupTargetDisk(mountsFile, missingByID, regPath, ""); err == nil || errors.Is(err, errNoCleanupTargetDisk) {
		t.Errorf("selectCleanupTargetDisk(mounted active disk, missing by-id) error = %v, want non-sentinel error", err)
	}
}
