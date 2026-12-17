// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/testing/protocmp"
)

func makeTestSnapshot(name, sourceDisk string, checkoutTimeUnix int64, creationTime time.Time) *computepb.InstantSnapshot {
	creationTimeStr := creationTime.Format(time.RFC3339)
	timeStr := strconv.FormatInt(checkoutTimeUnix, 10)
	sourceDiskURI := fmt.Sprintf("projects/test-project/zones/us-central1-a/disks/%s", sourceDisk)
	return &computepb.InstantSnapshot{
		Name:              &name,
		CreationTimestamp: &creationTimeStr,
		SourceDisk:        &sourceDiskURI,
		Labels: map[string]string{
			"base_checkout_time": timeStr,
		},
	}
}

func TestGroupSnapshotsByGeneration(t *testing.T) {
	now := time.Now()
	// All incremental builds can share the same base_checkout_time (e.g. 6 hours ago),
	// but were created at different times from distinct source disks.
	baseTime := now.Add(-6 * time.Hour).Unix()

	snaps := []*computepb.InstantSnapshot{
		// Generation 1 (newest, 30m ago) - 4 replicas on source disk 1
		makeTestSnapshot("snap-gen1-0", "disk-gen1", baseTime, now.Add(-30*time.Minute)),
		makeTestSnapshot("snap-gen1-1", "disk-gen1", baseTime, now.Add(-29*time.Minute)),
		makeTestSnapshot("snap-gen1-2", "disk-gen1", baseTime, now.Add(-28*time.Minute)),
		makeTestSnapshot("snap-gen1-3", "disk-gen1", baseTime, now.Add(-27*time.Minute)),
		// Generation 2 (90m ago) - 4 replicas on source disk 2
		makeTestSnapshot("snap-gen2-0", "disk-gen2", baseTime, now.Add(-90*time.Minute)),
		makeTestSnapshot("snap-gen2-1", "disk-gen2", baseTime, now.Add(-89*time.Minute)),
		makeTestSnapshot("snap-gen2-2", "disk-gen2", baseTime, now.Add(-88*time.Minute)),
		makeTestSnapshot("snap-gen2-3", "disk-gen2", baseTime, now.Add(-87*time.Minute)),
		// Generation 3 (3h ago) - 2 replicas on source disk 3
		makeTestSnapshot("snap-gen3-0", "disk-gen3", baseTime, now.Add(-180*time.Minute)),
		makeTestSnapshot("snap-gen3-1", "disk-gen3", baseTime, now.Add(-179*time.Minute)),
		// Generation 4 (5h ago) on source disk 4
		makeTestSnapshot("snap-gen4-0", "disk-gen4", baseTime, now.Add(-5*time.Hour)),
	}

	t.Run("Groups snapshots by source disk descending", func(t *testing.T) {
		got := groupSnapshotsByGeneration(snaps)
		want := [][]*computepb.InstantSnapshot{
			{snaps[3], snaps[2], snaps[1], snaps[0]},
			{snaps[7], snaps[6], snaps[5], snaps[4]},
			{snaps[9], snaps[8]},
			{snaps[10]},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("groupSnapshotsByGeneration() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("Unsorted input snapshots", func(t *testing.T) {
		// Pass reverse-ordered snapshots to verify defensive sorting
		reversed := []*computepb.InstantSnapshot{
			snaps[10], snaps[9], snaps[8], snaps[7], snaps[6],
			snaps[5], snaps[4], snaps[3], snaps[2], snaps[1], snaps[0],
		}
		got := groupSnapshotsByGeneration(reversed)
		want := [][]*computepb.InstantSnapshot{
			{snaps[3], snaps[2], snaps[1], snaps[0]},
			{snaps[7], snaps[6], snaps[5], snaps[4]},
			{snaps[9], snaps[8]},
			{snaps[10]},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("groupSnapshotsByGeneration(reversed) mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("Fallback to creationTimestamp when source disk is empty", func(t *testing.T) {
		t1 := now.Add(-30 * time.Minute)
		t2 := now.Add(-60 * time.Minute)
		t1Str := t1.Format(time.RFC3339)
		t2Str := t2.Format(time.RFC3339)
		name1A := "snap-1a"
		name1B := "snap-1b"
		name2A := "snap-2a"

		snap1A := &computepb.InstantSnapshot{
			Name:              &name1A,
			CreationTimestamp: &t1Str,
		}
		snap1B := &computepb.InstantSnapshot{
			Name:              &name1B,
			CreationTimestamp: &t1Str,
		}
		snap2A := &computepb.InstantSnapshot{
			Name:              &name2A,
			CreationTimestamp: &t2Str,
		}

		got := groupSnapshotsByGeneration([]*computepb.InstantSnapshot{snap1A, snap2A, snap1B})
		want := [][]*computepb.InstantSnapshot{
			{snap1A, snap1B},
			{snap2A},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("groupSnapshotsByGeneration() with empty source disk mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("Groups snapshots by generation_id across multiple source disks", func(t *testing.T) {
		gen1ID := "gen-1-1786980000"
		gen2ID := "gen-2-1786970000"

		// Generation 1: created across 2 source disks (Disk A and Disk B) with the same generation_id
		snapGen1DiskA0 := makeTestSnapshot("snap-g1-a-0", "disk-g1-a", baseTime, now.Add(-30*time.Minute))
		snapGen1DiskA0.Labels["generation_id"] = gen1ID
		snapGen1DiskA1 := makeTestSnapshot("snap-g1-a-1", "disk-g1-a", baseTime, now.Add(-29*time.Minute))
		snapGen1DiskA1.Labels["generation_id"] = gen1ID
		snapGen1DiskB0 := makeTestSnapshot("snap-g1-b-0", "disk-g1-b", baseTime, now.Add(-28*time.Minute))
		snapGen1DiskB0.Labels["generation_id"] = gen1ID
		snapGen1DiskB1 := makeTestSnapshot("snap-g1-b-1", "disk-g1-b", baseTime, now.Add(-27*time.Minute))
		snapGen1DiskB1.Labels["generation_id"] = gen1ID

		// Generation 2: earlier incremental run sharing the SAME base_checkout_time, but different generation_id
		snapGen2DiskA0 := makeTestSnapshot("snap-g2-a-0", "disk-g2-a", baseTime, now.Add(-90*time.Minute))
		snapGen2DiskA0.Labels["generation_id"] = gen2ID
		snapGen2DiskB0 := makeTestSnapshot("snap-g2-b-0", "disk-g2-b", baseTime, now.Add(-89*time.Minute))
		snapGen2DiskB0.Labels["generation_id"] = gen2ID

		multiSnaps := []*computepb.InstantSnapshot{
			snapGen1DiskA0, snapGen1DiskA1, snapGen1DiskB0, snapGen1DiskB1,
			snapGen2DiskA0, snapGen2DiskB0,
		}

		got := groupSnapshotsByGeneration(multiSnaps)
		want := [][]*computepb.InstantSnapshot{
			{snapGen1DiskB1, snapGen1DiskB0, snapGen1DiskA1, snapGen1DiskA0},
			{snapGen2DiskB0, snapGen2DiskA0},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("groupSnapshotsByGeneration() with generation_id mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("Empty or malformed inputs", func(t *testing.T) {
		if len(groupSnapshotsByGeneration(nil)) != 0 {
			t.Errorf("expected 0 generations for nil input")
		}

		invalidSnap := &computepb.InstantSnapshot{
			CreationTimestamp: new(string), // empty string
		}
		if len(groupSnapshotsByGeneration([]*computepb.InstantSnapshot{invalidSnap})) != 0 {
			t.Errorf("expected 0 generations for invalid creation timestamp")
		}
	})
}

func TestSortSnapshots(t *testing.T) {
	now := time.Now()
	snapOld := makeTestSnapshot("snap-old", "disk-1", now.Add(-2*time.Hour).Unix(), now.Add(-2*time.Hour))
	snapMid := makeTestSnapshot("snap-mid", "disk-2", now.Add(-1*time.Hour).Unix(), now.Add(-1*time.Hour))
	snapNew := makeTestSnapshot("snap-new", "disk-3", now.Unix(), now)

	snaps := []*computepb.InstantSnapshot{snapOld, snapNew, snapMid}
	sortSnapshots(snaps)

	want := []*computepb.InstantSnapshot{snapNew, snapMid, snapOld}
	if diff := cmp.Diff(want, snaps, protocmp.Transform()); diff != "" {
		t.Errorf("sortSnapshots() mismatch (-want +got):\n%s", diff)
	}
}

func TestIsSnapshotValid(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	t.Run("valid snapshot", func(t *testing.T) {
		snap := makeTestSnapshot("snap-valid", "disk-1", now.Add(-1*time.Hour).Unix(), now.Add(-1*time.Hour))
		if !isSnapshotValid(ctx, snap, 4*time.Hour, "us-central1-a") {
			t.Errorf("expected snapshot to be valid")
		}
	})

	t.Run("expired snapshot", func(t *testing.T) {
		snap := makeTestSnapshot("snap-expired", "disk-1", now.Add(-6*time.Hour).Unix(), now.Add(-6*time.Hour))
		if isSnapshotValid(ctx, snap, 4*time.Hour, "us-central1-a") {
			t.Errorf("expected snapshot to be invalid due to age")
		}
	})

	t.Run("missing base_checkout_time", func(t *testing.T) {
		snap := &computepb.InstantSnapshot{
			Labels: map[string]string{},
		}
		if isSnapshotValid(ctx, snap, 4*time.Hour, "us-central1-a") {
			t.Errorf("expected snapshot without label to be invalid")
		}
	})
}

func TestCacheKeyLabels(t *testing.T) {
	key := "board=x64/product=core/variants=asan"
	label := createSnapshotKeyLabel(key)
	if len(label) == 0 || len(label) > 63 {
		t.Errorf("label length %d out of bounds (1-63)", len(label))
	}
	validLabel := regexp.MustCompile(`^[a-z0-9_-]+$`)
	if !validLabel.MatchString(label) {
		t.Errorf("label %q contains invalid characters for GCE", label)
	}

	key2 := "board=arm64/product=core/variants=asan"
	label2 := createSnapshotKeyLabel(key2)
	if label == label2 {
		t.Errorf("expected distinct labels for distinct keys, got %q", label)
	}
}

func makeLabeledTestSnapshot(name, sourceDiskURI string, creationTime time.Time, builderLabel, generationID string) *computepb.InstantSnapshot {
	creationTimeStr := creationTime.Format(time.RFC3339)
	timeStr := strconv.FormatInt(creationTime.Unix(), 10)
	labels := map[string]string{
		"base_checkout_time": timeStr,
	}
	if builderLabel != "" {
		labels["builder"] = builderLabel
	}
	if generationID != "" {
		labels["generation_id"] = generationID
	}
	return &computepb.InstantSnapshot{
		Name:              &name,
		CreationTimestamp: &creationTimeStr,
		SourceDisk:        &sourceDiskURI,
		Labels:            labels,
	}
}

func TestIsRateLimitError(t *testing.T) {
	t.Run("GCE RESOURCE_OPERATION_RATE_EXCEEDED", func(t *testing.T) {
		err := errors.New("googleapi: Error 429: Rate limit exceeded (RESOURCE_OPERATION_RATE_EXCEEDED)")
		if !isRateLimitError(err) {
			t.Errorf("expected isRateLimitError to return true for %v", err)
		}
	})

	t.Run("GCE too frequent operations", func(t *testing.T) {
		err := errors.New("googleapi: Error 400: Too frequent operations made on the same resource")
		if !isRateLimitError(err) {
			t.Errorf("expected isRateLimitError to return true for %v", err)
		}
	})

	t.Run("Unrelated 404 error", func(t *testing.T) {
		err := errors.New("googleapi: Error 404: Not Found")
		if isRateLimitError(err) {
			t.Errorf("expected isRateLimitError to return false for %v", err)
		}
	})

	t.Run("Nil error", func(t *testing.T) {
		if isRateLimitError(nil) {
			t.Errorf("expected isRateLimitError to return false for nil")
		}
	})
}

func TestGetDiskConfig(t *testing.T) {
	t.Run("c4 machine family uses Hyperdisk", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c4"}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c4: %v", err)
		}
		if cfg.Type != "hyperdisk-balanced" || cfg.SizeGB != HyperdiskSizeGB {
			t.Errorf("unexpected disk config for c4: %+v", cfg)
		}
	})

	t.Run("n2-32 machine family uses optimally sized PD-SSD (1334GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "n2", Cores: 32}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for n2: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 1334 || cfg.ClampedToMin || cfg.MinFloorGB != MinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for n2-32: %+v", cfg)
		}
	})

	t.Run("n2-64 machine family uses optimally sized PD-SSD", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "n2", Cores: 64}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for n2: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 2667 {
			t.Errorf("unexpected disk config for n2-64: %+v", cfg)
		}
	})
	t.Run("n2d-96 machine family uses optimally sized PD-SSD", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "n2d", Cores: 96}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for n2d: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 3334 {
			t.Errorf("unexpected disk config for n2d-96: %+v", cfg)
		}
	})

	t.Run("c3-88 machine family uses optimally sized PD-SSD", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3", Cores: 88}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 3334 {
			t.Errorf("unexpected disk config for c3-88: %+v", cfg)
		}
	})

	t.Run("c3d-30 with 1TB attached storage clamps to MinCacheDiskSizeGB floor (1300GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3d", Cores: 30, AttachedPDSSDSizeGB: 1000}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3d: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != MinCacheDiskSizeGB || !cfg.ClampedToMin || cfg.MinFloorGB != MinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for c3d-30 with 1TB attached: %+v", cfg)
		}
	})

	t.Run("c3d-60 with 1TB attached storage clamps to LargeMachineMinCacheDiskSizeGB floor (1800GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3d", Cores: 60, AttachedPDSSDSizeGB: 1000}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3d: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != LargeMachineMinCacheDiskSizeGB || !cfg.ClampedToMin || cfg.MinFloorGB != LargeMachineMinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for c3d-60 with 1TB attached: %+v", cfg)
		}
	})

	t.Run("c3-88 with 2TB attached storage clamps to LargeMachineMinCacheDiskSizeGB floor (1800GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3", Cores: 88, AttachedPDSSDSizeGB: 2000}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != LargeMachineMinCacheDiskSizeGB || !cfg.ClampedToMin || cfg.MinFloorGB != LargeMachineMinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for c3-88 with 2TB attached: %+v", cfg)
		}
	})

	t.Run("c3-44 with 2TB attached storage clamps to MinCacheDiskSizeGB floor (1300GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3", Cores: 44, AttachedPDSSDSizeGB: 2000}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != MinCacheDiskSizeGB || !cfg.ClampedToMin || cfg.MinFloorGB != MinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for c3-44 with 2TB attached: %+v", cfg)
		}
	})

	t.Run("c3d-30 with 2TB attached storage clamps to MinCacheDiskSizeGB floor (1300GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3d", Cores: 30, AttachedPDSSDSizeGB: 2000}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3d: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != MinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for c3d-30 with 2TB attached: %+v", cfg)
		}
	})

	t.Run("c3d-30 with 0GB attached storage provisions full 2000GB", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "c3d", Cores: 30, AttachedPDSSDSizeGB: 0}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for c3d: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 2000 {
			t.Errorf("unexpected disk config for c3d-30 with 0GB attached: %+v", cfg)
		}
	})

	t.Run("n2-32 with 20GB boot disk uses optimally sized PD-SSD (1314GB)", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "n2", Cores: 32, AttachedPDSSDSizeGB: 20}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for n2: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != 1314 || cfg.ClampedToMin || cfg.MinFloorGB != MinCacheDiskSizeGB {
			t.Errorf("unexpected disk config for n2-32 with 20GB attached: %+v", cfg)
		}
	})

	t.Run("unsupported machine family returns error", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "unsupported-family"}
		if _, err := getDiskConfig(vm); err == nil {
			t.Errorf("expected error for unsupported machine family")
		}
	})
}

func TestExtractDiskName(t *testing.T) {
	uri := "https://www.googleapis.com/compute/v1/projects/my-project/zones/us-central1-a/disks/cache-disk-123"
	if name := extractDiskName(uri); name != "cache-disk-123" {
		t.Errorf("expected disk name 'cache-disk-123', got %q", name)
	}
}

func TestGetNewDiskName(t *testing.T) {
	t.Run("public bot instance generates valid disk name", func(t *testing.T) {
		name, err := getNewDiskName("us-central1-a", "bot-us-central1-a-0042")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		// GCE resource names must conform to RFC1035 and be 1-63 characters long.
		if len(name) > 63 {
			t.Errorf("disk name %q length %d exceeds 63 characters", name, len(name))
		}
		if !strings.HasPrefix(name, "cache-disk-public-0042-") {
			t.Errorf("disk name %q missing expected prefix", name)
		}
	})

	t.Run("internal bot instance generates internal disk name", func(t *testing.T) {
		name, err := getNewDiskName("us-central1-b", "bot-internal-us-central1-b-9999")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(name) > 63 {
			t.Errorf("disk name %q length %d exceeds 63 characters", name, len(name))
		}
		if !strings.HasPrefix(name, "cache-disk-internal-9999-") {
			t.Errorf("disk name %q missing expected internal prefix", name)
		}
	})

	t.Run("fallback zone in same region generates valid disk name", func(t *testing.T) {
		name, err := getNewDiskName("us-east1-b", "fuchsia-try-c3-88-us-east1-c-9-s7zt")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(name) > 63 {
			t.Errorf("disk name %q length %d exceeds 63 characters", name, len(name))
		}
		if !strings.HasPrefix(name, "cache-disk-public-9-s7zt-") {
			t.Errorf("disk name %q missing expected prefix", name)
		}
	})

	t.Run("missing zone in instance name returns error", func(t *testing.T) {
		if _, err := getNewDiskName("us-central1-a", "invalid-instance-name"); err == nil {
			t.Errorf("expected error when zone is not in instance name")
		}
	})
}

func TestFindOldGenerationDisksToDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	t.Run("defaults to 1 generation when maxRetainedGenerations is 0", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-1", now.Add(-1*time.Hour), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2", "projects/p/zones/z/disks/disk-2", now.Add(-2*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-3", "projects/p/zones/z/disks/disk-3", now.Add(-3*time.Hour), "target-builder", "gen-3"),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 0)
		want := []string{"disk-2", "disk-3"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("explicitly retains 1 generation and deletes older generations", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-1", now.Add(-1*time.Hour), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2", "projects/p/zones/z/disks/disk-2", now.Add(-2*time.Hour), "target-builder", "gen-2"),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 1)
		want := []string{"disk-2"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("negative maxRetainedGenerations defaults to 1 generation", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-1", now.Add(-1*time.Hour), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2", "projects/p/zones/z/disks/disk-2", now.Add(-2*time.Hour), "target-builder", "gen-2"),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", -1)
		want := []string{"disk-2"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("deletes disks beyond custom maxRetainedGenerations with deduplicated replicas", func(t *testing.T) {
		// 7 generations, each with 2 snapshot replicas pointing to the same source disk
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-gen-1-1", "projects/p/zones/z/disks/disk-gen-1", now.Add(-1*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-1-2", "projects/p/zones/z/disks/disk-gen-1", now.Add(-1*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-2-1", "projects/p/zones/z/disks/disk-gen-2", now.Add(-2*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-2-2", "projects/p/zones/z/disks/disk-gen-2", now.Add(-2*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-3-1", "projects/p/zones/z/disks/disk-gen-3", now.Add(-3*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-3-2", "projects/p/zones/z/disks/disk-gen-3", now.Add(-3*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-4-1", "projects/p/zones/z/disks/disk-gen-4", now.Add(-4*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-4-2", "projects/p/zones/z/disks/disk-gen-4", now.Add(-4*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-5-1", "projects/p/zones/z/disks/disk-gen-5", now.Add(-5*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-5-2", "projects/p/zones/z/disks/disk-gen-5", now.Add(-5*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-6-1", "projects/p/zones/z/disks/disk-gen-6", now.Add(-6*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-6-2", "projects/p/zones/z/disks/disk-gen-6", now.Add(-6*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-7-1", "projects/p/zones/z/disks/disk-gen-7", now.Add(-7*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-gen-7-2", "projects/p/zones/z/disks/disk-gen-7", now.Add(-7*time.Hour), "target-builder", ""),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 5)
		want := []string{"disk-gen-6", "disk-gen-7"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("no deletions when generations <= maxRetainedGenerations", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-gen-1", now.Add(-1*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-2", "projects/p/zones/z/disks/disk-gen-2", now.Add(-2*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-3", "projects/p/zones/z/disks/disk-gen-3", now.Add(-3*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-4", "projects/p/zones/z/disks/disk-gen-4", now.Add(-4*time.Hour), "target-builder", ""),
			makeLabeledTestSnapshot("snap-5", "projects/p/zones/z/disks/disk-gen-5", now.Add(-5*time.Hour), "target-builder", ""),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 5)
		if len(got) != 0 {
			t.Errorf("expected 0 disks to delete, got %v", got)
		}
	})

	t.Run("isolates multiple builder keys independently", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			// builder-a has 6 generations (should delete disk-a-6 with limit 5)
			makeLabeledTestSnapshot("snap-a-1", "projects/p/zones/z/disks/disk-a-1", now.Add(-1*time.Hour), "builder-a", ""),
			makeLabeledTestSnapshot("snap-a-2", "projects/p/zones/z/disks/disk-a-2", now.Add(-2*time.Hour), "builder-a", ""),
			makeLabeledTestSnapshot("snap-a-3", "projects/p/zones/z/disks/disk-a-3", now.Add(-3*time.Hour), "builder-a", ""),
			makeLabeledTestSnapshot("snap-a-4", "projects/p/zones/z/disks/disk-a-4", now.Add(-4*time.Hour), "builder-a", ""),
			makeLabeledTestSnapshot("snap-a-5", "projects/p/zones/z/disks/disk-a-5", now.Add(-5*time.Hour), "builder-a", ""),
			makeLabeledTestSnapshot("snap-a-6", "projects/p/zones/z/disks/disk-a-6", now.Add(-6*time.Hour), "builder-a", ""),
			// builder-b has 3 generations (should delete nothing with limit 5)
			makeLabeledTestSnapshot("snap-b-1", "projects/p/zones/z/disks/disk-b-1", now.Add(-1*time.Hour), "builder-b", ""),
			makeLabeledTestSnapshot("snap-b-2", "projects/p/zones/z/disks/disk-b-2", now.Add(-2*time.Hour), "builder-b", ""),
			makeLabeledTestSnapshot("snap-b-3", "projects/p/zones/z/disks/disk-b-3", now.Add(-3*time.Hour), "builder-b", ""),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 5)
		want := []string{"disk-a-6"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("filters by keyFilter correctly", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-a-1", "projects/p/zones/z/disks/disk-a-1", now.Add(-1*time.Hour), createSnapshotKeyLabel("key-a"), ""),
			makeLabeledTestSnapshot("snap-a-2", "projects/p/zones/z/disks/disk-a-2", now.Add(-2*time.Hour), createSnapshotKeyLabel("key-a"), ""),
			makeLabeledTestSnapshot("snap-a-3", "projects/p/zones/z/disks/disk-a-3", now.Add(-3*time.Hour), createSnapshotKeyLabel("key-a"), ""),
			makeLabeledTestSnapshot("snap-a-4", "projects/p/zones/z/disks/disk-a-4", now.Add(-4*time.Hour), createSnapshotKeyLabel("key-a"), ""),
			makeLabeledTestSnapshot("snap-a-5", "projects/p/zones/z/disks/disk-a-5", now.Add(-5*time.Hour), createSnapshotKeyLabel("key-a"), ""),
			makeLabeledTestSnapshot("snap-a-6", "projects/p/zones/z/disks/disk-a-6", now.Add(-6*time.Hour), createSnapshotKeyLabel("key-a"), ""),
		}

		// When keyFilter matches key-b, key-a is ignored even if > 5 generations
		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "key-b", 5)
		if len(got) != 0 {
			t.Errorf("expected 0 disks to delete when keyFilter does not match, got %v", got)
		}

		// When keyFilter matches key-a, disk-a-6 is deleted
		gotMatch := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "key-a", 5)
		want := []string{"disk-a-6"}
		if diff := cmp.Diff(want, gotMatch); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("deletes all source disks in multi-source-disk generations", func(t *testing.T) {
		// 6 generations, each with 2 source disks (Disk A and Disk B)
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1-a", "projects/p/zones/z/disks/disk-1-a", now.Add(-1*time.Hour), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-b", "projects/p/zones/z/disks/disk-1-b", now.Add(-1*time.Hour), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2-a", "projects/p/zones/z/disks/disk-2-a", now.Add(-2*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-b", "projects/p/zones/z/disks/disk-2-b", now.Add(-2*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-3-a", "projects/p/zones/z/disks/disk-3-a", now.Add(-3*time.Hour), "target-builder", "gen-3"),
			makeLabeledTestSnapshot("snap-3-b", "projects/p/zones/z/disks/disk-3-b", now.Add(-3*time.Hour), "target-builder", "gen-3"),
			makeLabeledTestSnapshot("snap-4-a", "projects/p/zones/z/disks/disk-4-a", now.Add(-4*time.Hour), "target-builder", "gen-4"),
			makeLabeledTestSnapshot("snap-4-b", "projects/p/zones/z/disks/disk-4-b", now.Add(-4*time.Hour), "target-builder", "gen-4"),
			makeLabeledTestSnapshot("snap-5-a", "projects/p/zones/z/disks/disk-5-a", now.Add(-5*time.Hour), "target-builder", "gen-5"),
			makeLabeledTestSnapshot("snap-5-b", "projects/p/zones/z/disks/disk-5-b", now.Add(-5*time.Hour), "target-builder", "gen-5"),
			makeLabeledTestSnapshot("snap-6-a", "projects/p/zones/z/disks/disk-6-a", now.Add(-6*time.Hour), "target-builder", "gen-6"),
			makeLabeledTestSnapshot("snap-6-b", "projects/p/zones/z/disks/disk-6-b", now.Add(-6*time.Hour), "target-builder", "gen-6"),
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "", 5)
		want := []string{"disk-6-a", "disk-6-b"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() multi-source-disk mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("retains in-progress generation without evicting completed generations", func(t *testing.T) {
		// Gen 0 is mid-create-cache-entry (created 20s ago, only 1 of 4 replicas so far).
		// Gen 1 (5m ago, 4 replicas) and Gen 2 (10m ago, 4 replicas) are completed.
		// Gen 3 (20m ago, 4 replicas) is an older completed generation.
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-0-a", "projects/p/zones/z/disks/disk-0-a", now.Add(-20*time.Second), "target-builder", "gen-0"),
			makeLabeledTestSnapshot("snap-1-a", "projects/p/zones/z/disks/disk-1-a", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-b", "projects/p/zones/z/disks/disk-1-b", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-c", "projects/p/zones/z/disks/disk-1-a", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-d", "projects/p/zones/z/disks/disk-1-b", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2-a", "projects/p/zones/z/disks/disk-2-a", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-b", "projects/p/zones/z/disks/disk-2-b", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-c", "projects/p/zones/z/disks/disk-2-a", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-d", "projects/p/zones/z/disks/disk-2-b", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-3-a", "projects/p/zones/z/disks/disk-3-a", now.Add(-20*time.Minute), "target-builder", "gen-3"),
			makeLabeledTestSnapshot("snap-3-b", "projects/p/zones/z/disks/disk-3-b", now.Add(-20*time.Minute), "target-builder", "gen-3"),
			makeLabeledTestSnapshot("snap-3-c", "projects/p/zones/z/disks/disk-3-a", now.Add(-20*time.Minute), "target-builder", "gen-3"),
			makeLabeledTestSnapshot("snap-3-d", "projects/p/zones/z/disks/disk-3-b", now.Add(-20*time.Minute), "target-builder", "gen-3"),
		}

		// With maxRetainedGenerations = 2, Gen 0 (in-progress) plus Gen 1 and Gen 2
		// (the 2 newest settled generations) must be retained, and only Gen 3 deleted.
		got := findOldGenerationDisksToDeleteAt(ctx, "us-central1-a", snaps, "", 2, now)
		want := []string{"disk-3-a", "disk-3-b"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDeleteAt() with in-progress generation mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("treats just-finished generation with half or more replicas as settled", func(t *testing.T) {
		// Gen 0 just finished create-cache-entry 5s ago with 2 of 4 replicas (e.g. 1 of 2 source disks succeeded).
		// Gen 1 (5m ago, 4 replicas) and Gen 2 (10m ago, 4 replicas) are older settled generations.
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-0-a", "projects/p/zones/z/disks/disk-0-a", now.Add(-35*time.Second), "target-builder", "gen-0"),
			makeLabeledTestSnapshot("snap-0-b", "projects/p/zones/z/disks/disk-0-a", now.Add(-5*time.Second), "target-builder", "gen-0"),
			makeLabeledTestSnapshot("snap-1-a", "projects/p/zones/z/disks/disk-1-a", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-b", "projects/p/zones/z/disks/disk-1-b", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-c", "projects/p/zones/z/disks/disk-1-a", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-d", "projects/p/zones/z/disks/disk-1-b", now.Add(-5*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2-a", "projects/p/zones/z/disks/disk-2-a", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-b", "projects/p/zones/z/disks/disk-2-b", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-c", "projects/p/zones/z/disks/disk-2-a", now.Add(-10*time.Minute), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-d", "projects/p/zones/z/disks/disk-2-b", now.Add(-10*time.Minute), "target-builder", "gen-2"),
		}

		got := findOldGenerationDisksToDeleteAt(ctx, "us-central1-a", snaps, "", 2, now)
		want := []string{"disk-2-a", "disk-2-b"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDeleteAt() with just-finished generation mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("evicts older larger generation when newer settled generations have fewer replicas", func(t *testing.T) {
		// Gen 0 (10m ago, 2 replicas) and Gen 1 (20m ago, 2 replicas) are newer settled generations,
		// while Gen 2 (1h ago, 4 replicas) is an older generation.
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-0-a", "projects/p/zones/z/disks/disk-0-a", now.Add(-10*time.Minute), "target-builder", "gen-0"),
			makeLabeledTestSnapshot("snap-0-b", "projects/p/zones/z/disks/disk-0-a", now.Add(-10*time.Minute), "target-builder", "gen-0"),
			makeLabeledTestSnapshot("snap-1-a", "projects/p/zones/z/disks/disk-1-a", now.Add(-20*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-1-b", "projects/p/zones/z/disks/disk-1-a", now.Add(-20*time.Minute), "target-builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2-a", "projects/p/zones/z/disks/disk-2-a", now.Add(-1*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-b", "projects/p/zones/z/disks/disk-2-b", now.Add(-1*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-c", "projects/p/zones/z/disks/disk-2-a", now.Add(-1*time.Hour), "target-builder", "gen-2"),
			makeLabeledTestSnapshot("snap-2-d", "projects/p/zones/z/disks/disk-2-b", now.Add(-1*time.Hour), "target-builder", "gen-2"),
		}

		got := findOldGenerationDisksToDeleteAt(ctx, "us-central1-a", snaps, "", 2, now)
		want := []string{"disk-2-a", "disk-2-b"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDeleteAt() chronological eviction mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestSelectGenerationsForMount(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	t.Run("orders complete generations ahead of in-progress generations", func(t *testing.T) {
		// Gen 1 (9s old, 1 replica) and Gen 2 (21s old, 2 replicas) are in-progress.
		// Gen 3 (3m old, 4 replicas) and Gen 4 (10m old, 4 replicas) are complete.
		gen1Snap0 := makeLabeledTestSnapshot("snap-g1-0", "projects/p/zones/z/disks/disk-g1-a", now.Add(-9*time.Second), "builder", "gen-1")

		gen2Snap0 := makeLabeledTestSnapshot("snap-g2-0", "projects/p/zones/z/disks/disk-g2-a", now.Add(-22*time.Second), "builder", "gen-2")
		gen2Snap1 := makeLabeledTestSnapshot("snap-g2-1", "projects/p/zones/z/disks/disk-g2-b", now.Add(-21*time.Second), "builder", "gen-2")

		gen3Snap0 := makeLabeledTestSnapshot("snap-g3-0", "projects/p/zones/z/disks/disk-g3-a", now.Add(-4*time.Minute), "builder", "gen-3")
		gen3Snap1 := makeLabeledTestSnapshot("snap-g3-1", "projects/p/zones/z/disks/disk-g3-b", now.Add(-4*time.Minute+5*time.Second), "builder", "gen-3")
		gen3Snap2 := makeLabeledTestSnapshot("snap-g3-2", "projects/p/zones/z/disks/disk-g3-a", now.Add(-3*time.Minute-30*time.Second), "builder", "gen-3")
		gen3Snap3 := makeLabeledTestSnapshot("snap-g3-3", "projects/p/zones/z/disks/disk-g3-b", now.Add(-3*time.Minute), "builder", "gen-3")

		gen4Snap0 := makeLabeledTestSnapshot("snap-g4-0", "projects/p/zones/z/disks/disk-g4-a", now.Add(-11*time.Minute), "builder", "gen-4")
		gen4Snap1 := makeLabeledTestSnapshot("snap-g4-1", "projects/p/zones/z/disks/disk-g4-b", now.Add(-11*time.Minute+5*time.Second), "builder", "gen-4")
		gen4Snap2 := makeLabeledTestSnapshot("snap-g4-2", "projects/p/zones/z/disks/disk-g4-a", now.Add(-10*time.Minute-30*time.Second), "builder", "gen-4")
		gen4Snap3 := makeLabeledTestSnapshot("snap-g4-3", "projects/p/zones/z/disks/disk-g4-b", now.Add(-10*time.Minute), "builder", "gen-4")

		snaps := []*computepb.InstantSnapshot{
			gen1Snap0,
			gen2Snap0, gen2Snap1,
			gen3Snap0, gen3Snap1, gen3Snap2, gen3Snap3,
			gen4Snap0, gen4Snap1, gen4Snap2, gen4Snap3,
		}

		// With maxGenLimit = 2, the 2 complete generations (Gen 3, Gen 4) are selected
		// ahead of the in-progress generations (Gen 1, Gen 2).
		got := selectGenerationsForMount(snaps, 2, now)
		want := [][]*computepb.InstantSnapshot{
			{gen3Snap3, gen3Snap2, gen3Snap1, gen3Snap0},
			{gen4Snap3, gen4Snap2, gen4Snap1, gen4Snap0},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("selectGenerationsForMount(maxGenLimit=2) mismatch (-want +got):\n%s", diff)
		}

		// With maxGenLimit = 3, the 2 complete generations come first, followed by
		// the larger in-progress generation (Gen 2 before Gen 1).
		got3 := selectGenerationsForMount(snaps, 3, now)
		want3 := [][]*computepb.InstantSnapshot{
			{gen3Snap3, gen3Snap2, gen3Snap1, gen3Snap0},
			{gen4Snap3, gen4Snap2, gen4Snap1, gen4Snap0},
			{gen2Snap1, gen2Snap0},
		}
		if diff := cmp.Diff(want3, got3, protocmp.Transform()); diff != "" {
			t.Errorf("selectGenerationsForMount(maxGenLimit=3) mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("treats quiescent generation with at least half of replicas as complete", func(t *testing.T) {
		// Gen 1 finished 10 minutes ago with 2/4 replicas (e.g. 1 of 2 source disks succeeded).
		// Gen 2 finished 1 hour ago with 4/4 replicas.
		// Gen 3 finished 2 hours ago with 4/4 replicas.
		gen1Snap0 := makeLabeledTestSnapshot("snap-g1-0", "projects/p/zones/z/disks/disk-g1-a", now.Add(-11*time.Minute), "builder", "gen-1")
		gen1Snap1 := makeLabeledTestSnapshot("snap-g1-1", "projects/p/zones/z/disks/disk-g1-a", now.Add(-10*time.Minute), "builder", "gen-1")

		gen2Snap0 := makeLabeledTestSnapshot("snap-g2-0", "projects/p/zones/z/disks/disk-g2-a", now.Add(-60*time.Minute), "builder", "gen-2")
		gen2Snap1 := makeLabeledTestSnapshot("snap-g2-1", "projects/p/zones/z/disks/disk-g2-b", now.Add(-60*time.Minute), "builder", "gen-2")
		gen2Snap2 := makeLabeledTestSnapshot("snap-g2-2", "projects/p/zones/z/disks/disk-g2-a", now.Add(-60*time.Minute), "builder", "gen-2")
		gen2Snap3 := makeLabeledTestSnapshot("snap-g2-3", "projects/p/zones/z/disks/disk-g2-b", now.Add(-60*time.Minute), "builder", "gen-2")

		gen3Snap0 := makeLabeledTestSnapshot("snap-g3-0", "projects/p/zones/z/disks/disk-g3-a", now.Add(-120*time.Minute), "builder", "gen-3")
		gen3Snap1 := makeLabeledTestSnapshot("snap-g3-1", "projects/p/zones/z/disks/disk-g3-b", now.Add(-120*time.Minute), "builder", "gen-3")
		gen3Snap2 := makeLabeledTestSnapshot("snap-g3-2", "projects/p/zones/z/disks/disk-g3-a", now.Add(-120*time.Minute), "builder", "gen-3")
		gen3Snap3 := makeLabeledTestSnapshot("snap-g3-3", "projects/p/zones/z/disks/disk-g3-b", now.Add(-120*time.Minute), "builder", "gen-3")

		snaps := []*computepb.InstantSnapshot{
			gen1Snap0, gen1Snap1,
			gen2Snap0, gen2Snap1, gen2Snap2, gen2Snap3,
			gen3Snap0, gen3Snap1, gen3Snap2, gen3Snap3,
		}

		// Gen 1 (2/4 replicas, >2m old) is treated as complete and tried before Gen 2,
		// while Gen 3 exceeds maxGenLimit = 2.
		got := selectGenerationsForMount(snaps, 2, now)
		want := [][]*computepb.InstantSnapshot{
			{gen1Snap1, gen1Snap0},
			{gen2Snap0, gen2Snap1, gen2Snap2, gen2Snap3},
		}
		if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
			t.Errorf("selectGenerationsForMount() quiescent half-replicas mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestGetNewestSnapshotTimestamp(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	t.Run("returns newest timestamp for valid snapshots", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-1", now, "builder", "gen-1"),
			makeLabeledTestSnapshot("snap-2", "projects/p/zones/z/disks/disk-2", now.Add(-1*time.Hour), "builder", "gen-2"),
		}
		gotTime, ok := getNewestSnapshotTimestamp(snaps)
		if !ok {
			t.Fatalf("expected ok=true, got false")
		}
		if !gotTime.Equal(now) {
			t.Errorf("expected %v, got %v", now, gotTime)
		}
	})

	t.Run("returns false for empty slice", func(t *testing.T) {
		_, ok := getNewestSnapshotTimestamp(nil)
		if ok {
			t.Errorf("expected ok=false for nil slice")
		}
	})

	t.Run("returns false for invalid timestamp", func(t *testing.T) {
		badTime := "invalid-time"
		snaps := []*computepb.InstantSnapshot{
			{
				CreationTimestamp: &badTime,
			},
		}
		_, ok := getNewestSnapshotTimestamp(snaps)
		if ok {
			t.Errorf("expected ok=false for bad timestamp")
		}
	})
}

func TestHasNewerSnapshotGeneration(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	previousTime := now.Add(-30 * time.Minute)

	t.Run("returns true when fresh snapshots have newer timestamp", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-new", "projects/p/zones/z/disks/disk-new", now, "builder", "gen-new"),
		}
		if !hasNewerSnapshotGeneration(snaps, previousTime) {
			t.Errorf("expected true when fresh snapshot is newer than previousTime")
		}
	})

	t.Run("returns false when fresh snapshots have same or older timestamp", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-old", "projects/p/zones/z/disks/disk-old", previousTime, "builder", "gen-old"),
		}
		if hasNewerSnapshotGeneration(snaps, previousTime) {
			t.Errorf("expected false when fresh snapshot has same timestamp")
		}

		snapsOlder := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-older", "projects/p/zones/z/disks/disk-older", previousTime.Add(-1*time.Hour), "builder", "gen-older"),
		}
		if hasNewerSnapshotGeneration(snapsOlder, previousTime) {
			t.Errorf("expected false when fresh snapshot has older timestamp")
		}
	})

	t.Run("returns false for empty slice", func(t *testing.T) {
		if hasNewerSnapshotGeneration(nil, previousTime) {
			t.Errorf("expected false for nil slice")
		}
	})

	t.Run("returns true when previousTime is zero time and fresh snapshots exist", func(t *testing.T) {
		snaps := []*computepb.InstantSnapshot{
			makeLabeledTestSnapshot("snap-1", "projects/p/zones/z/disks/disk-1", now, "builder", "gen-1"),
		}
		if !hasNewerSnapshotGeneration(snaps, time.Time{}) {
			t.Errorf("expected true when previousTime is zero and fresh snapshot exists")
		}
	})
}

func TestGetKeyFilters(t *testing.T) {
	t.Run("cacheKey specified ignores builderName without fallback", func(t *testing.T) {
		got := getKeyFilters("custom-cache-key", "legacy-builder")
		want := []string{"custom-cache-key"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("getKeyFilters() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("only builderName specified uses builderName", func(t *testing.T) {
		got := getKeyFilters("", "legacy-builder")
		want := []string{"legacy-builder"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("getKeyFilters() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("neither specified returns empty string filter for all entries", func(t *testing.T) {
		got := getKeyFilters("", "")
		want := []string{""}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("getKeyFilters() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("identical cacheKey and builderName returns cacheKey", func(t *testing.T) {
		got := getKeyFilters("builder-name", "builder-name")
		want := []string{"builder-name"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("getKeyFilters() mismatch (-want +got):\n%s", diff)
		}
	})
}

func makeTestDisk(name, status string, users []string, creationTime time.Time) *computepb.Disk {
	creationTimeStr := creationTime.Format(time.RFC3339)
	return &computepb.Disk{
		Name:              &name,
		Status:            &status,
		Users:             users,
		CreationTimestamp: &creationTimeStr,
	}
}

func TestFindOrphanedCacheDisksToDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	minAge := 2 * time.Hour

	activeSnaps := []*computepb.InstantSnapshot{
		makeTestSnapshot("snap-1", "cache-disk-active-source-1", now.Unix(), now.Add(-3*time.Hour)),
		makeTestSnapshot("snap-2", "cache-disk-active-source-2", now.Unix(), now.Add(-5*time.Hour)),
	}

	t.Run("identifies unattached snapshot-less cache disks older than minAge", func(t *testing.T) {
		disks := []*computepb.Disk{
			// Eligible: cache-disk prefix, READY, no users, no snapshots, created 3h ago (> 2h)
			makeTestDisk("cache-disk-orphan-1", "READY", nil, now.Add(-3*time.Hour)),
			makeTestDisk("cache-disk-orphan-2", "READY", nil, now.Add(-5*time.Hour)),

			// Ineligible: younger than minAge (created 30m ago)
			makeTestDisk("cache-disk-young", "READY", nil, now.Add(-30*time.Minute)),

			// Ineligible: currently attached to a VM (users non-empty)
			makeTestDisk("cache-disk-in-use", "READY", []string{"https://www.googleapis.com/compute/v1/projects/p/zones/z/instances/vm-1"}, now.Add(-4*time.Hour)),

			// Ineligible: backing an active instant snapshot
			makeTestDisk("cache-disk-active-source-1", "READY", nil, now.Add(-4*time.Hour)),

			// Ineligible: non-READY status
			makeTestDisk("cache-disk-deleting", "DELETING", nil, now.Add(-4*time.Hour)),
			makeTestDisk("cache-disk-creating", "CREATING", nil, now.Add(-4*time.Hour)),

			// Ineligible: not a cache-disk (e.g. boot disk)
			makeTestDisk("fuchsia-internal-try-vm-boot", "READY", nil, now.Add(-4*time.Hour)),
		}

		got := findOrphanedCacheDisksToDelete(ctx, "us-central1-a", disks, activeSnaps, minAge)
		want := []string{"cache-disk-orphan-1", "cache-disk-orphan-2"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOrphanedCacheDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("handles invalid creation timestamp gracefully", func(t *testing.T) {
		badTime := "invalid-timestamp"
		name := "cache-disk-bad-time"
		status := "READY"
		disks := []*computepb.Disk{
			{
				Name:              &name,
				Status:            &status,
				CreationTimestamp: &badTime,
			},
		}

		got := findOrphanedCacheDisksToDelete(ctx, "us-central1-a", disks, nil, minAge)
		if len(got) != 0 {
			t.Errorf("expected 0 disks for invalid timestamp, got %v", got)
		}
	})

	t.Run("defaults to DefaultOrphanDiskMinAge when minAge <= 0", func(t *testing.T) {
		disks := []*computepb.Disk{
			// 1 hour old (less than DefaultOrphanDiskMinAge of 2h)
			makeTestDisk("cache-disk-1h", "READY", nil, now.Add(-1*time.Hour)),
			// 3 hours old (greater than DefaultOrphanDiskMinAge of 2h)
			makeTestDisk("cache-disk-3h", "READY", nil, now.Add(-3*time.Hour)),
		}

		got := findOrphanedCacheDisksToDelete(ctx, "us-central1-a", disks, nil, 0)
		want := []string{"cache-disk-3h"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOrphanedCacheDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestGetMountedCacheDiskName(t *testing.T) {
	tmpDir := t.TempDir()
	byIDDir := filepath.Join(tmpDir, "by-id")
	devDir := filepath.Join(tmpDir, "dev")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}

	dev1 := filepath.Join(devDir, "nvme0n2")
	dev2 := filepath.Join(devDir, "nvme0n3")
	if err := os.WriteFile(dev1, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dev2, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(dev1, filepath.Join(byIDDir, "google-cache-disk-public-0001-111")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dev2, filepath.Join(byIDDir, "google-cache-disk-public-0001-222")); err != nil {
		t.Fatal(err)
	}

	mountsFile := filepath.Join(tmpDir, "mounts")
	mountsContent := fmt.Sprintf("/dev/nvme0n1p1 / ext4 rw,relatime 0 0\n%s /mnt/shared-cache ext4 rw,relatime 0 0\n", dev2)
	if err := os.WriteFile(mountsFile, []byte(mountsContent), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := getMountedCacheDiskName(mountsFile, byIDDir, "/mnt/shared-cache")
	if err != nil {
		t.Fatalf("getMountedCacheDiskName() unexpected error: %v", err)
	}
	want := "cache-disk-public-0001-222"
	if got != want {
		t.Errorf("getMountedCacheDiskName() = %q, want %q", got, want)
	}

	if unmounted, err := getMountedCacheDiskName(mountsFile, byIDDir, "/mnt/other"); err != nil || unmounted != "" {
		t.Errorf("getMountedCacheDiskName(unmounted) = (%q, %v), want (\"\", nil)", unmounted, err)
	}

	if _, err := getMountedCacheDiskName(filepath.Join(tmpDir, "missing-mounts"), byIDDir, "/mnt/shared-cache"); err == nil {
		t.Errorf("getMountedCacheDiskName(missing mounts file) error = nil, want non-nil error")
	}
	if _, err := getMountedCacheDiskName(mountsFile, filepath.Join(tmpDir, "missing-by-id"), "/mnt/shared-cache"); err == nil {
		t.Errorf("getMountedCacheDiskName(missing by-id dir) error = nil, want non-nil error")
	}
}

func TestIsCacheDiskMounted(t *testing.T) {
	tmpDir := t.TempDir()
	byIDDir := filepath.Join(tmpDir, "by-id")
	devDir := filepath.Join(tmpDir, "dev")
	if err := os.MkdirAll(byIDDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(devDir, 0o755); err != nil {
		t.Fatal(err)
	}

	devActive := filepath.Join(devDir, "nvme0n2")
	devPool := filepath.Join(devDir, "nvme0n3")
	devUnmounted := filepath.Join(devDir, "nvme0n4")
	for _, d := range []string{devActive, devPool, devUnmounted} {
		if err := os.WriteFile(d, []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	diskActive := "cache-disk-public-0001-111"
	diskPool := "cache-disk-public-0001-222"
	diskUnmounted := "cache-disk-public-0001-333"
	if err := os.Symlink(devActive, filepath.Join(byIDDir, "google-"+diskActive)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(devPool, filepath.Join(byIDDir, "google-"+diskPool)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(devUnmounted, filepath.Join(byIDDir, "google-"+diskUnmounted)); err != nil {
		t.Fatal(err)
	}

	mountsFile := filepath.Join(tmpDir, "mounts")
	mountsContent := strings.Join([]string{
		"/dev/nvme0n1p1 / ext4 rw,relatime 0 0",
		fmt.Sprintf("%s %s ext4 rw,noatime 0 0", devActive, DefaultSharedCacheMountPoint),
		fmt.Sprintf("%s %s/%s ext4 rw,noatime 0 0", devPool, DefaultSharedCachePoolDir, diskPool),
	}, "\n") + "\n"
	if err := os.WriteFile(mountsFile, []byte(mountsContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Active mount at /mnt/shared-cache is detected.
	if mounted, err := isCacheDiskMounted(mountsFile, byIDDir, diskActive); err != nil || !mounted {
		t.Errorf("isCacheDiskMounted(%q) = (%v, %v), want (true, nil)", diskActive, mounted, err)
	}
	// Inactive warm pool mount at /mnt/shared-cache-pool/<disk> is detected.
	if mounted, err := isCacheDiskMounted(mountsFile, byIDDir, diskPool); err != nil || !mounted {
		t.Errorf("isCacheDiskMounted(%q) = (%v, %v), want (true, nil)", diskPool, mounted, err)
	}
	// Attached disk mounted at neither location returns (false, nil).
	if mounted, err := isCacheDiskMounted(mountsFile, byIDDir, diskUnmounted); err != nil || mounted {
		t.Errorf("isCacheDiskMounted(%q) = (%v, %v), want (false, nil)", diskUnmounted, mounted, err)
	}
	// Empty disk name and empty target mount point return empty/false without error.
	if mounted, err := isCacheDiskMounted(mountsFile, byIDDir, ""); err != nil || mounted {
		t.Errorf("isCacheDiskMounted(\"\") = (%v, %v), want (false, nil)", mounted, err)
	}
	if dev, err := findMountDevice(mountsFile, ""); err != nil || dev != "" {
		t.Errorf("findMountDevice(empty) = (%q, %v), want (\"\", nil)", dev, err)
	}
	// Invalid or non-cache disk names (including path-traversal, malformed RFC 1035, and >63-char inputs) return an error.
	tooLongName := "cache-disk-" + strings.Repeat("a", 60)
	for _, badName := range []string{"../shared-cache", "..", ".", "sub/disk", "boot-disk", "networked-disk", "cache-disk-", "cache-disk--", "cache-disk-foo-", tooLongName} {
		if mounted, err := isCacheDiskMounted(mountsFile, byIDDir, badName); err == nil || mounted {
			t.Errorf("isCacheDiskMounted(%q) = (%v, %v), want (false, error)", badName, mounted, err)
		}
	}
	// Missing/unreadable mounts file or by-id dir returns a non-nil error so callers fail safely instead of detaching blindly.
	missingMounts := filepath.Join(tmpDir, "missing")
	if _, err := findMountDevice(missingMounts, DefaultSharedCacheMountPoint); err == nil {
		t.Errorf("findMountDevice(missing file) error = nil, want non-nil error")
	}
	if _, err := isCacheDiskMounted(missingMounts, byIDDir, diskActive); err == nil {
		t.Errorf("isCacheDiskMounted(missing file) error = nil, want non-nil error")
	}
	if _, err := isCacheDiskMounted(mountsFile, filepath.Join(tmpDir, "missing-by-id"), diskActive); err == nil {
		t.Errorf("isCacheDiskMounted(missing by-id dir) error = nil, want non-nil error")
	}
}

func TestUnmountCacheDiskArgs(t *testing.T) {
	for _, badName := range []string{"", "boot-disk", "../shared-cache", "cache-disk--"} {
		if got, err := unmountCacheDiskArgs(badName); err == nil {
			t.Errorf("unmountCacheDiskArgs(%q) = (%v, nil), want validation error", badName, got)
		}
	}

	got, err := unmountCacheDiskArgs("cache-disk-bot-123")
	if err != nil {
		t.Fatalf("unmountCacheDiskArgs(valid) unexpected error: %v", err)
	}
	want := []string{
		"/usr/local/cipd/shared_cache/linux-amd64/mount_disk",
		"--unmount",
		"--logtostderr",
		"--disk_name=cache-disk-bot-123",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("unmountCacheDiskArgs(valid) mismatch (-want +got):\n%s", diff)
	}
}

func TestFilterSnapshotsForVM(t *testing.T) {
	ctx := context.Background()
	makeSnap := func(name string, sizeGB int64) *computepb.InstantSnapshot {
		return &computepb.InstantSnapshot{Name: &name, DiskSizeGb: &sizeGB}
	}
	snaps := []*computepb.InstantSnapshot{
		makeSnap("snap-1000", 1000),
		makeSnap("snap-1300", 1300),
		makeSnap("snap-1800", 1800),
	}

	t.Run("trybot keeps undersized snapshots", func(t *testing.T) {
		vm := VMDetails{InstanceName: "fuchsia-try-c3-44-us-east1-b-1", MachineFamily: "c3", Cores: 44}
		got := filterSnapshotsForVM(ctx, vm, snaps)
		if len(got) != 3 {
			t.Errorf("got %d snapshots on trybot, want 3", len(got))
		}
	})

	t.Run("CI regular VM skips snapshots below MinCacheDiskSizeGB", func(t *testing.T) {
		vm := VMDetails{InstanceName: "fuchsia-ci-n2-32-ssd4-us-central1-c-1", MachineFamily: "n2", Cores: 32}
		got := filterSnapshotsForVM(ctx, vm, snaps)
		if len(got) != 2 || got[0].GetName() != "snap-1300" || got[1].GetName() != "snap-1800" {
			t.Errorf("unexpected filtered snapshots on CI regular VM: %+v", got)
		}
	})

	t.Run("CI large VM skips snapshots below LargeMachineMinCacheDiskSizeGB", func(t *testing.T) {
		vm := VMDetails{InstanceName: "fuchsia-ci-c3-88-us-central1-c-1", MachineFamily: "c3", Cores: 88}
		got := filterSnapshotsForVM(ctx, vm, snaps)
		if len(got) != 1 || got[0].GetName() != "snap-1800" {
			t.Errorf("unexpected filtered snapshots on CI large VM: %+v", got)
		}
	})

	t.Run("CI c4 hyperdisk keeps all snapshots", func(t *testing.T) {
		vm := VMDetails{InstanceName: "fuchsia-ci-c4-96-us-central1-c-1", MachineFamily: "c4", Cores: 96}
		got := filterSnapshotsForVM(ctx, vm, snaps)
		if len(got) != 3 {
			t.Errorf("got %d snapshots on CI c4 VM, want 3", len(got))
		}
	})
}
