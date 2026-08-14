// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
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
		reversed := make([]*computepb.InstantSnapshot, len(snaps))
		for i, snap := range snaps {
			reversed[len(snaps)-1-i] = snap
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

func TestIsRateLimitError(t *testing.T) {
	testCases := []struct {
		name     string
		err      error
		expected bool
	}{
		{
			name:     "GCE RESOURCE_OPERATION_RATE_EXCEEDED",
			err:      errors.New("googleapi: Error 429: Rate limit exceeded (RESOURCE_OPERATION_RATE_EXCEEDED)"),
			expected: true,
		},
		{
			name:     "GCE too frequent operations",
			err:      errors.New("googleapi: Error 400: Too frequent operations made on the same resource"),
			expected: true,
		},
		{
			name:     "Unrelated 404 error",
			err:      errors.New("googleapi: Error 404: Not Found"),
			expected: false,
		},
		{
			name:     "Nil error",
			err:      nil,
			expected: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if actual := isRateLimitError(tc.err); actual != tc.expected {
				t.Errorf("isRateLimitError(%v) = %v, expected %v", tc.err, actual, tc.expected)
			}
		})
	}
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

	t.Run("n2 machine family uses PD-SSD", func(t *testing.T) {
		vm := VMDetails{MachineFamily: "n2"}
		cfg, err := getDiskConfig(vm)
		if err != nil {
			t.Fatalf("unexpected error for n2: %v", err)
		}
		if cfg.Type != "pd-ssd" || cfg.SizeGB != PersistentDiskSizeGB {
			t.Errorf("unexpected disk config for n2: %+v", cfg)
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

func TestFindOldGenerationDisksToDelete(t *testing.T) {
	ctx := context.Background()
	now := time.Now()

	t.Run("deletes disks beyond MaxRetainedGenerations with deduplicated replicas", func(t *testing.T) {
		var snaps []*computepb.InstantSnapshot
		// 7 generations, each with 2 snapshot replicas pointing to the same source disk
		for gen := 1; gen <= 7; gen++ {
			diskURI := fmt.Sprintf("projects/p/zones/z/disks/disk-gen-%d", gen)
			snapTime := now.Add(time.Duration(-gen) * time.Hour)
			for rep := 1; rep <= 2; rep++ {
				snapName := fmt.Sprintf("snap-gen-%d-rep-%d", gen, rep)
				snap := makeTestSnapshot(snapName, diskURI, snapTime.Unix(), snapTime)
				snap.Labels["builder"] = "target-builder"
				snaps = append(snaps, snap)
			}
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "")
		want := []string{"disk-gen-6", "disk-gen-7"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("no deletions when generations <= MaxRetainedGenerations", func(t *testing.T) {
		var snaps []*computepb.InstantSnapshot
		for gen := 1; gen <= 5; gen++ {
			diskURI := fmt.Sprintf("projects/p/zones/z/disks/disk-gen-%d", gen)
			snapTime := now.Add(time.Duration(-gen) * time.Hour)
			snap := makeTestSnapshot(fmt.Sprintf("snap-%d", gen), diskURI, snapTime.Unix(), snapTime)
			snap.Labels["builder"] = "target-builder"
			snaps = append(snaps, snap)
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "")
		if len(got) != 0 {
			t.Errorf("expected 0 disks to delete, got %v", got)
		}
	})

	t.Run("isolates multiple builder keys independently", func(t *testing.T) {
		var snaps []*computepb.InstantSnapshot
		// builder-a has 6 generations (should delete disk-a-6)
		for gen := 1; gen <= 6; gen++ {
			diskURI := fmt.Sprintf("projects/p/zones/z/disks/disk-a-%d", gen)
			snapTime := now.Add(time.Duration(-gen) * time.Hour)
			snap := makeTestSnapshot(fmt.Sprintf("snap-a-%d", gen), diskURI, snapTime.Unix(), snapTime)
			snap.Labels["builder"] = "builder-a"
			snaps = append(snaps, snap)
		}
		// builder-b has 3 generations (should delete nothing)
		for gen := 1; gen <= 3; gen++ {
			diskURI := fmt.Sprintf("projects/p/zones/z/disks/disk-b-%d", gen)
			snapTime := now.Add(time.Duration(-gen) * time.Hour)
			snap := makeTestSnapshot(fmt.Sprintf("snap-b-%d", gen), diskURI, snapTime.Unix(), snapTime)
			snap.Labels["builder"] = "builder-b"
			snaps = append(snaps, snap)
		}

		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "")
		want := []string{"disk-a-6"}

		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("filters by keyFilter correctly", func(t *testing.T) {
		var snaps []*computepb.InstantSnapshot
		for gen := 1; gen <= 6; gen++ {
			diskURI := fmt.Sprintf("projects/p/zones/z/disks/disk-a-%d", gen)
			snapTime := now.Add(time.Duration(-gen) * time.Hour)
			snap := makeTestSnapshot(fmt.Sprintf("snap-a-%d", gen), diskURI, snapTime.Unix(), snapTime)
			snap.Labels["builder"] = createSnapshotKeyLabel("key-a")
			snaps = append(snaps, snap)
		}

		// When keyFilter matches key-b, key-a is ignored even if > 5 generations
		got := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "key-b")
		if len(got) != 0 {
			t.Errorf("expected 0 disks to delete when keyFilter does not match, got %v", got)
		}

		// When keyFilter matches key-a, disk-a-6 is deleted
		gotMatch := findOldGenerationDisksToDelete(ctx, "us-central1-a", snaps, "key-a")
		want := []string{"disk-a-6"}
		if diff := cmp.Diff(want, gotMatch); diff != "" {
			t.Errorf("findOldGenerationDisksToDelete() mismatch (-want +got):\n%s", diff)
		}
	})
}
