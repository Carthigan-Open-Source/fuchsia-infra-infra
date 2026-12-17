// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"cloud.google.com/go/compute/metadata"
	"go.chromium.org/luci/common/logging"
	"google.golang.org/api/iterator"
	"google.golang.org/protobuf/proto"
)

// VMDetails contains metadata about the GCE instance running the build.
type VMDetails struct {
	// ProjectID is the GCP Project ID where the VM resides.
	ProjectID string
	// Zone is the GCE Zone where the VM is running.
	Zone string
	// InstanceName is the hostname/name of the GCE instance.
	InstanceName string
	// MachineFamily is the detected GCE machine family (e.g., "n2", "c4").
	MachineFamily string
	// Cores is the number of vCPUs detected on the instance.
	Cores int
	// AttachedPDSSDSizeGB is the total capacity in GB of non-cache pd-ssd disks
	// already attached to the instance (including the boot disk and any secondary disks).
	AttachedPDSSDSizeGB int64
}

// getVMDetails gets the VM details from the metadata server.
func getVMDetails(ctx context.Context) (*VMDetails, error) {
	if !metadata.OnGCE() {
		return nil, fmt.Errorf("not running on Google Cloud Compute Engine")
	}
	zone, err := metadata.ZoneWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("get the zone: %w", err)
	}
	logging.Infof(ctx, "Zone is: %s.", zone)
	instanceName, err := metadata.InstanceNameWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("get the instance name: %w", err)
	}
	logging.Infof(ctx, "Instance name is: %s.", instanceName)

	machineFamily, cores, err := getMachineDetails(ctx)
	if err != nil {
		return nil, fmt.Errorf("get machine details: %w", err)
	}
	logging.Infof(ctx, "Machine family is: %s, Cores: %d.", machineFamily, cores)

	// In LUCI Swarming environments, the official Go SDKs are redirected to a
	// local security proxy via the GCE_METADATA_HOST environment variable.
	// Because this proxy intentionally stubs out structural infrastructure
	// data to protect IAM tokens, the standard metadata package returns
	// "none" for the Project ID. The getRealProjectID function is necessary
	// to ignore the proxy variable and make a raw HTTP request directly to
	// the true GCP metadata server at metadata.google.internal.
	// For more information on how to query the metadata server, see:
	// https://docs.cloud.google.com/compute/docs/metadata/querying-metadata#metadata_server_endpoints
	projectID, err := getRealProjectID(ctx)
	if err != nil {
		return nil, fmt.Errorf("could not fetch project ID: %w", err)
	}
	logging.Infof(ctx, "Real project ID: %s.", projectID)

	attachedPDSSDGB, err := getAttachedPDSSDSizeGB(ctx, machineFamily)
	if err != nil {
		return nil, fmt.Errorf("get attached pd-ssd disk size: %w", err)
	}
	logging.Infof(ctx, "Detected %d GB of existing attached pd-ssd storage.", attachedPDSSDGB)

	return &VMDetails{
		ProjectID:           projectID,
		Zone:                zone,
		InstanceName:        instanceName,
		MachineFamily:       machineFamily,
		Cores:               cores,
		AttachedPDSSDSizeGB: attachedPDSSDGB,
	}, nil
}

// getAttachedPDSSDSizeGB discovers the total size (in GB) of pd-ssd disks
// already attached to the current VM instance (such as the boot disk and any
// secondary persistent disks), excluding any active cache disks and local scratch SSDs.
// This discovers disk capacities directly by inspecting local block devices and
// filesystem metadata, avoiding any dependency on the GCE 'compute.instances.get'
// IAM permission.
func getAttachedPDSSDSizeGB(ctx context.Context, machineFamily string) (int64, error) {
	switch machineFamily {
	case "c3", "c3d", "n2", "n2d":
		sizeGB, err := getAttachedPersistentDiskSizeGB(ctx)
		if err != nil {
			return 0, fmt.Errorf("detect attached persistent disk size: %w", err)
		}
		return sizeGB, nil
	default:
		return 0, nil
	}
}

// getAttachedPersistentDiskSizeGB detects the combined size of all persistent disks
// attached to the VM (excluding cache disks and local SSDs) by inspecting /dev/disk/by-id/.
func getAttachedPersistentDiskSizeGB(ctx context.Context) (int64, error) {
	seenDevs := make(map[string]bool)
	var totalGB int64
	var discoveredDisks []string

	// Inspect /dev/disk/by-id/ for all persistent disks
	files, err := os.ReadDir("/dev/disk/by-id")
	if err != nil {
		return 0, fmt.Errorf("read /dev/disk/by-id: %w", err)
	}

	for _, file := range files {
		name := file.Name()
		if strings.Contains(name, "-part") {
			continue
		}
		// Only inspect Google-managed disk device links
		if !strings.HasPrefix(name, "google-") {
			continue
		}
		// Exclude cache disks and local scratch SSDs
		if strings.HasPrefix(name, "google-cache-disk-") || strings.HasPrefix(name, "google-local-") {
			logging.Infof(ctx, "Skipping non-persistent or cache disk in /dev/disk/by-id: %s", name)
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join("/dev/disk/by-id", name))
		if err != nil {
			logging.Warningf(ctx, "Failed to resolve symlink for /dev/disk/by-id/%s: %v", name, err)
			continue
		}
		baseDev := stripPartitionSuffix(filepath.Base(target))
		if seenDevs[baseDev] {
			logging.Infof(ctx, "Skipping already inspected underlying block device %s (%s)", baseDev, name)
			continue
		}
		seenDevs[baseDev] = true
		size, err := getBlockDevSizeGB(target)
		if err != nil {
			logging.Warningf(ctx, "Failed to determine block device size for %s (%s): %v", name, target, err)
			continue
		}
		if size > 0 {
			logging.Infof(ctx, "Discovered attached persistent disk: %s -> %s (%d GB)", name, target, size)
			totalGB += size
			discoveredDisks = append(discoveredDisks, fmt.Sprintf("%s (%d GB)", name, size))
		}
	}

	if totalGB == 0 {
		return 0, fmt.Errorf("no attached persistent disks found in /dev/disk/by-id")
	}

	logging.Infof(ctx, "Discovered %d attached persistent disk(s) [%s], totalling %d GB", len(discoveredDisks), strings.Join(discoveredDisks, ", "), totalGB)
	return totalGB, nil
}

func getBlockDevSizeGB(devPath string) (int64, error) {
	if realPath, err := filepath.EvalSymlinks(devPath); err == nil {
		devPath = realPath
	}
	baseDev := filepath.Base(devPath)
	// Strip partition suffix if a partition path was passed (e.g., sda1 -> sda, nvme0n1p1 -> nvme0n1)
	baseDev = stripPartitionSuffix(baseDev)

	sizeFile := filepath.Join("/sys/block", baseDev, "size")
	data, err := os.ReadFile(sizeFile)
	if err != nil {
		return 0, err
	}
	sectors, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return 0, err
	}
	// Sector size is 512 bytes. GCE disk sizes in GB are in GiB (1024^3 bytes).
	bytes := sectors * 512
	sizeGB := bytes / (1024 * 1024 * 1024)
	return sizeGB, nil
}

func stripPartitionSuffix(dev string) string {
	// For NVMe devices like nvme0n1p1, strip the "p<digits>" suffix
	if strings.Contains(dev, "nvme") {
		if idx := strings.LastIndex(dev, "p"); idx != -1 {
			if _, err := strconv.Atoi(dev[idx+1:]); err == nil {
				return dev[:idx]
			}
		}
		return dev
	}
	// For SCSI/Virtio devices like sda1, vda1, strip trailing digits
	return strings.TrimRight(dev, "0123456789")
}

var (
	ciRegex  = regexp.MustCompile(`(?i)-ci-`)
	tryRegex = regexp.MustCompile(`(?i)-try-`)
)

// isPostsubmit returns true if the GCE VM instance name indicates a postsubmit (CI) machine.
// Matches "-ci-" for postsubmit machines and "-try-" for presubmit machines.
func isPostsubmit(ctx context.Context, instanceName string) bool {
	if instanceName != "" {
		if tryRegex.MatchString(instanceName) {
			logging.Infof(ctx, "Instance name %q matches presubmit (try) pattern", instanceName)
			return false
		}
		if ciRegex.MatchString(instanceName) {
			logging.Infof(ctx, "Instance name %q matches postsubmit (CI) pattern", instanceName)
			return true
		}
	}
	logging.Infof(ctx, "Instance name %q does not match postsubmit (CI) pattern", instanceName)
	return false
}

// getRealMetadata queries the actual GCE metadata server, bypassing the LUCI local proxy.
func getRealMetadata(ctx context.Context, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://metadata.google.internal/computeMetadata/v1/"+path, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}

	// This header is strictly required by Google Cloud
	req.Header.Set("Metadata-Flavor", "Google")

	// Use a short timeout so we don't hang if testing this locally outside of GCP
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata server returned status: %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read metadata body: %w", err)
	}

	return strings.TrimSpace(string(bodyBytes)), nil
}

// getRealProjectID bypasses the LUCI local proxy and asks the actual GCE
// metadata server for the GCP Project ID.
func getRealProjectID(ctx context.Context) (string, error) {
	projectID, err := getRealMetadata(ctx, "project/project-id")
	if err != nil {
		return "", fmt.Errorf("fetch project ID: %w", err)
	}

	if projectID == "" || projectID == "none" {
		return "", fmt.Errorf("metadata server returned invalid project ID: '%s'", projectID)
	}

	return projectID, nil
}

// getMachineDetails detects the machine family and CPU core count (e.g. "n2", 32) from the metadata server.
func getMachineDetails(ctx context.Context) (string, int, error) {
	if !metadata.OnGCE() {
		return "", 0, fmt.Errorf("not running on Google Cloud Compute Engine")
	}
	// Bypass the LUCI local proxy as it may stub out machine-type.
	machineType, err := getRealMetadata(ctx, "instance/machine-type")
	if err != nil {
		return "", 0, fmt.Errorf("get machine type from metadata: %w", err)
	}
	// machineType is like "projects/123456789/machineTypes/n2-standard-32"
	parts := strings.Split(machineType, "/")
	machineTypeName := parts[len(parts)-1] // e.g. "n2-standard-32"

	familyParts := strings.Split(machineTypeName, "-")

	cores := 0
	if len(familyParts) >= 3 {
		// Cores are typically at index 2 for both standard and custom machine types
		if c, err := strconv.Atoi(familyParts[2]); err == nil {
			cores = c
		}
	}
	if cores == 0 {
		cores = runtime.NumCPU() // safe fallback if parsing fails
	}
	return familyParts[0], cores, nil
}

// DiskConfig defines the provisioning parameters for the cache disk.
type DiskConfig struct {
	// Type is the GCE disk type (e.g., "pd-ssd", "hyperdisk-balanced").
	Type string
	// SizeGB is the size of the disk in Gigabytes.
	SizeGB int64
	// TargetTotalGB is the total persistent storage capacity needed to maximize IOPS.
	TargetTotalGB int64
	// AttachedPDSSDSizeGB is the existing attached persistent storage offset.
	AttachedPDSSDSizeGB int64
	// MinFloorGB is the minimum cache disk size floor applied for this VM size.
	MinFloorGB int64
	// ClampedToMin is true if the optimal size fell below MinFloorGB and was clamped.
	ClampedToMin bool
	// ProvisionedIOPS is the provisioned IOPS (only applicable for Hyperdisks).
	ProvisionedIOPS int64
	// ProvisionedThroughput is the provisioned throughput in MB/s (only applicable for Hyperdisks).
	ProvisionedThroughput int64
}

// isLargeMachine reports whether a VM with the given vCPU count is a large machine
// that can run the largest Fuchsia builders and requires a higher cache disk floor.
func isLargeMachine(cores int) bool {
	return cores >= LargeMachineMinCores
}

// minCacheDiskSizeGB returns the minimum provisioned cache disk size in GB for the VM.
func minCacheDiskSizeGB(cores int) int64 {
	if isLargeMachine(cores) {
		return LargeMachineMinCacheDiskSizeGB
	}
	return MinCacheDiskSizeGB
}

// getDiskConfig returns the disk configuration based on the machine family.
func getDiskConfig(vmDetails VMDetails) (*DiskConfig, error) {
	switch vmDetails.MachineFamily {
	case "c4":
		return &DiskConfig{
			Type:                  "hyperdisk-balanced",
			SizeGB:                HyperdiskSizeGB,
			ProvisionedIOPS:       HyperdiskProvisionedIOPS,
			ProvisionedThroughput: HyperdiskProvisionedThroughput,
		}, nil
	case "c3", "n2", "c3d", "n2d":
		// Calculate optimal disk size based on IOPS required to max out the specific machine type
		// pd-ssd natively provides 30 IOPS / GB.
		targetIOPS := 40000 // safe baseline fallback
		switch vmDetails.MachineFamily {
		case "n2", "n2d":
			if vmDetails.Cores >= 80 {
				targetIOPS = 100000
			} else if vmDetails.Cores >= 64 {
				targetIOPS = 80000
			} else {
				targetIOPS = 40000
			}
		case "c3", "c3d":
			// the C3 architectures have significantly higher I/O bandwidth interconnects per core
			if vmDetails.Cores >= 88 {
				targetIOPS = 100000
			} else if vmDetails.Cores >= 44 {
				targetIOPS = 80000
			} else {
				targetIOPS = 60000 // e.g. c3d-standard-30 gives a higher baseline than n2-32
			}
		}
		targetTotalGB := int64((targetIOPS + 29) / 30) // ceil division

		// GCE pools pd-ssd IOPS and throughput across all attached pd-ssd disks on the VM.
		// Offset the cache disk size by the pd-ssd storage already attached (boot disk and
		// any secondary disks), while maintaining the VM-tier minimum floor so the cache disk
		// always has enough physical capacity for the largest Fuchsia build outputs.
		minFloor := minCacheDiskSizeGB(vmDetails.Cores)
		optimalSize := targetTotalGB - vmDetails.AttachedPDSSDSizeGB
		clampedToMin := false
		if optimalSize < minFloor {
			optimalSize = minFloor
			clampedToMin = true
		}

		return &DiskConfig{
			Type:                "pd-ssd",
			SizeGB:              optimalSize,
			TargetTotalGB:       targetTotalGB,
			AttachedPDSSDSizeGB: vmDetails.AttachedPDSSDSizeGB,
			MinFloorGB:          minFloor,
			ClampedToMin:        clampedToMin,
		}, nil
	default:
		return nil, fmt.Errorf("unknown or unsupported machine family type: %q", vmDetails.MachineFamily)
	}
}

// getNewDiskName generates a unique GCE disk name using the format:
// "cache-disk-<fleet-prefix>-<bot-suffix>-<unix-nano>" (e.g. "cache-disk-internal-0042-1711234567890123456").
// Using UnixNano ensures uniqueness across rapid sub-second retries and failovers while staying
// comfortably within GCE's 63-character resource name limit.
func getNewDiskName(zone, instanceName string) (string, error) {
	_, after, found := strings.Cut(instanceName, zone+"-")
	if !found {
		// Fallback-zone VMs may run in a sibling zone in the same region while
		// keeping the original zone in their hostname (e.g. zone="us-east1-b",
		// instance="...-us-east1-c-9-s7zt").
		if idx := strings.LastIndex(zone, "-"); idx > 0 {
			region := zone[:idx]
			if _, regionAfter, regionFound := strings.Cut(instanceName, region+"-"); regionFound {
				if _, suffix, sepFound := strings.Cut(regionAfter, "-"); sepFound && suffix != "" {
					after = suffix
					found = true
				}
			}
		}
	}
	if !found {
		return "", fmt.Errorf("zone %s not found in instance name %s", zone, instanceName)
	}
	prefix := "public"
	if strings.Contains(instanceName, "internal") {
		prefix = "internal"
	}
	return fmt.Sprintf("cache-disk-%s-%s-%d", prefix, after, time.Now().UnixNano()), nil
}

// findMountDevice streams mountsFile (e.g., "/proc/1/mounts") and returns the
// backing device (fields[0]) for the topmost active mount at targetMountPoint,
// or "" if targetMountPoint is not mounted. Returns an error if mountsFile
// cannot be opened or read.
func findMountDevice(mountsFile, targetMountPoint string) (string, error) {
	if targetMountPoint == "" {
		return "", nil
	}
	cleanTarget := filepath.Clean(targetMountPoint)
	f, err := os.Open(mountsFile)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var mountedDev string
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		fields := strings.Fields(line)
		if len(fields) >= 2 && filepath.Clean(fields[1]) == cleanTarget {
			mountedDev = fields[0]
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return mountedDev, nil
			}
			return "", err
		}
	}
}

// resolveCacheDiskFromDevice maps a mounted block device path (e.g., "/dev/nvme0n2")
// back to its GCE cache disk name ("cache-disk-...") via symlinks in byIDDir.
// Returns ("", nil) if mountedDev is empty or does not match a google-cache-disk-* symlink.
func resolveCacheDiskFromDevice(byIDDir, mountedDev string) (string, error) {
	if mountedDev == "" {
		return "", nil
	}
	realMountedDev, err := filepath.EvalSymlinks(mountedDev)
	if err != nil {
		realMountedDev = mountedDev
	}

	files, err := os.ReadDir(byIDDir)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", byIDDir, err)
	}
	for _, file := range files {
		name := file.Name()
		if !strings.HasPrefix(name, "google-cache-disk-") || strings.Contains(name, "-part") {
			continue
		}
		target, err := filepath.EvalSymlinks(filepath.Join(byIDDir, name))
		if err != nil {
			continue
		}
		if target == realMountedDev {
			return strings.TrimPrefix(name, "google-"), nil
		}
	}
	return "", nil
}

// getMountedCacheDiskName inspects mountsFile (e.g., "/proc/1/mounts") and byIDDir
// to find the GCE disk name of the cache disk currently mounted at mountPoint (e.g., "/mnt/shared-cache").
// Returns ("", nil) if mountPoint is not mounted or does not match a google-cache-disk-* device,
// or a non-nil error if mountsFile or byIDDir cannot be read.
func getMountedCacheDiskName(mountsFile, byIDDir, mountPoint string) (string, error) {
	mountedDev, err := findMountDevice(mountsFile, mountPoint)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", mountsFile, err)
	}
	if mountedDev == "" {
		return "", nil
	}
	return resolveCacheDiskFromDevice(byIDDir, mountedDev)
}

const maxGCEDiskNameLen = 63

var validCacheDiskNameRe = regexp.MustCompile(`^cache-disk-[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

func validateCacheDiskName(diskName string) error {
	if len(diskName) > maxGCEDiskNameLen || !validCacheDiskNameRe.MatchString(diskName) {
		return fmt.Errorf("invalid cache disk name %q (must match %s and be at most %d chars)", diskName, validCacheDiskNameRe.String(), maxGCEDiskNameLen)
	}
	return nil
}

// isCacheDiskMounted reports whether diskName is currently mounted either at
// DefaultSharedCacheMountPoint ("/mnt/shared-cache") or at its persistent pool
// directory ("/mnt/shared-cache-pool/<diskName>") using a single pass over mountsFile.
func isCacheDiskMounted(mountsFile, byIDDir, diskName string) (bool, error) {
	if diskName == "" {
		return false, nil
	}
	if err := validateCacheDiskName(diskName); err != nil {
		return false, err
	}
	poolTarget := filepath.Clean(filepath.Join(DefaultSharedCachePoolDir, diskName))
	activeTarget := filepath.Clean(DefaultSharedCacheMountPoint)

	f, err := os.Open(mountsFile)
	if err != nil {
		return false, fmt.Errorf("inspect %s: %w", mountsFile, err)
	}
	defer f.Close()

	var poolMounted bool
	var activeDev string
	reader := bufio.NewReader(f)
	for {
		line, err := reader.ReadString('\n')
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			mp := filepath.Clean(fields[1])
			if mp == poolTarget {
				poolMounted = true
			}
			if mp == activeTarget {
				activeDev = fields[0]
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return false, fmt.Errorf("inspect %s: %w", mountsFile, err)
		}
	}

	if poolMounted {
		return true, nil
	}
	if activeDev == "" {
		return false, nil
	}
	activeDisk, err := resolveCacheDiskFromDevice(byIDDir, activeDev)
	if err != nil {
		return false, err
	}
	return activeDisk == diskName, nil
}

// createBlankDisk creates a blank zonal disk with the given disk name.
func createBlankDisk(ctx context.Context, vmDetails VMDetails, diskName string) (string, error) {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return "", fmt.Errorf("unable to create a new disks rest client: %w", err)
	}
	defer disksClient.Close()

	config, err := getDiskConfig(vmDetails)
	if err != nil {
		return "", fmt.Errorf("get disk config: %w", err)
	}

	if config.ClampedToMin {
		logging.Infof(ctx, "Calculated cache disk size %d GB (%d GB target - %d GB attached) is below minimum cache disk size %d GB; clamping cache disk to %d GB floor.",
			config.TargetTotalGB-config.AttachedPDSSDSizeGB, config.TargetTotalGB, config.AttachedPDSSDSizeGB, config.MinFloorGB, config.SizeGB)
	}
	logging.Infof(ctx, "Provisioning blank cache disk %s: size=%d GB, type=%s (machine=%s, cores=%d, attached_pd_ssd=%d GB, min_floor=%d GB)",
		diskName, config.SizeGB, config.Type, vmDetails.MachineFamily, vmDetails.Cores, vmDetails.AttachedPDSSDSizeGB, config.MinFloorGB)

	diskTypeURI := fmt.Sprintf("projects/%s/zones/%s/diskTypes/%s", vmDetails.ProjectID, vmDetails.Zone, config.Type)
	baseCheckoutTime := strconv.FormatInt(time.Now().Unix(), 10)

	// Define a blank disk (no sourceImage or sourceSnapshot)
	disk := &computepb.Disk{
		Name:   &diskName,
		Zone:   &vmDetails.Zone,
		Type:   &diskTypeURI,
		SizeGb: &config.SizeGB,
		Labels: map[string]string{
			"base_checkout_time": baseCheckoutTime,
		},
	}
	if config.ProvisionedIOPS > 0 {
		disk.ProvisionedIops = &config.ProvisionedIOPS
	}
	if config.ProvisionedThroughput > 0 {
		disk.ProvisionedThroughput = &config.ProvisionedThroughput
	}

	req := &computepb.InsertDiskRequest{
		Project:      vmDetails.ProjectID,
		Zone:         vmDetails.Zone,
		DiskResource: disk,
	}

	op, err := disksClient.Insert(ctx, req)
	if err != nil {
		return "", fmt.Errorf("unable to create a blank disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return "", fmt.Errorf("unable to wait for the operation: %w", err)
	}

	logging.Infof(ctx, "Blank disk %s created. Ready for file copy.", diskName)
	return baseCheckoutTime, nil
}

// attachDisk attaches a disk to the VM and waits for the device to be available.
func attachDisk(ctx context.Context, vmDetails VMDetails, diskName string) error {
	if err := attachDiskToInstance(ctx, vmDetails, diskName); err != nil {
		return fmt.Errorf("attach a disk: %w", err)
	}
	diskPath := fmt.Sprintf("/dev/disk/by-id/google-%s", diskName)
	if err := waitForDevice(ctx, diskPath, 5*time.Minute); err != nil {
		return fmt.Errorf("wait for disk device to be attached to the VM: %w", err)
	}
	if sizeGB, err := getBlockDevSizeGB(diskPath); err == nil && sizeGB > 0 {
		logging.Infof(ctx, "Disk %s (%d GB) attached to instance %s at %s.", diskName, sizeGB, vmDetails.InstanceName, diskPath)
	} else {
		logging.Infof(ctx, "Disk %s attached to instance %s at %s.", diskName, vmDetails.InstanceName, diskPath)
	}
	time.Sleep(2 * time.Second)
	return nil
}

// attachDiskToInstance attaches an existing zonal disk to a running VM instance.
func attachDiskToInstance(ctx context.Context, vmDetails VMDetails, diskName string) error {
	instancesClient, err := compute.NewInstancesRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("unable to create a new instances rest client: %w", err)
	}
	defer instancesClient.Close()

	// Construct the full URI for the disk source
	// Format: projects/{project}/zones/{zone}/disks/{diskName}
	diskSourceURI := fmt.Sprintf("projects/%s/zones/%s/disks/%s", vmDetails.ProjectID, vmDetails.Zone, diskName)
	// Define an attached disk
	attachedDisk := &computepb.AttachedDisk{
		Source:     proto.String(diskSourceURI),
		DeviceName: proto.String(diskName), // Name seen inside the OS (ex: /dev/disk/by-id/google-my-disk)
		Mode:       proto.String(computepb.AttachedDisk_READ_WRITE.String()),
		Type:       proto.String(computepb.AttachedDisk_PERSISTENT.String()),
		AutoDelete: proto.Bool(true),
	}
	req := &computepb.AttachDiskInstanceRequest{
		Project:              vmDetails.ProjectID,
		Zone:                 vmDetails.Zone,
		Instance:             vmDetails.InstanceName,
		AttachedDiskResource: attachedDisk,
	}

	op, err := instancesClient.AttachDisk(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to attach disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for the operation: %w", err)
	}

	logging.Infof(ctx, "Disk %s attached to instance %s successfully.", diskName, vmDetails.InstanceName)
	return nil
}

// waitForDevice polls the Linux filesystem until the hardware device appears
func waitForDevice(ctx context.Context, devicePath string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		// os.Stat checks if the file physically exists yet
		if _, err := os.Stat(devicePath); err == nil {
			// The kernel has successfully created the device!
			logging.Infof(ctx, "os.Stat %s succeeded. The kernel has successfully created the device!", devicePath)
			return nil
		}

		// Wait 1 second or until context is cancelled
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}

	return fmt.Errorf("timeout: device %s never appeared in the OS after %v", devicePath, timeout)
}

// detachDisk detaches a zonal disk from a running VM instance.
func detachDisk(ctx context.Context, vmDetails VMDetails, diskName string) error {
	instancesClient, err := compute.NewInstancesRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("unable to create a new instances rest client: %w", err)
	}
	defer instancesClient.Close()

	logging.Infof(ctx, "Detaching disk %s from instance %s...", diskName, vmDetails.InstanceName)
	req := &computepb.DetachDiskInstanceRequest{
		Project:    vmDetails.ProjectID,
		Zone:       vmDetails.Zone,
		Instance:   vmDetails.InstanceName,
		DeviceName: diskName, // This must match the DeviceName used during attach
	}

	op, err := instancesClient.DetachDisk(ctx, req)
	if err != nil {
		return fmt.Errorf("detach disk: %w", err)
	}

	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("detach operation failed: %w", err)
	}

	logging.Infof(ctx, "Disk %s detached successfully.", diskName)
	return nil
}

// deleteDisk deletes a zonal disk.
func deleteDisk(ctx context.Context, vmDetails VMDetails, diskName string) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("unable to create a new disks rest client: %w", err)
	}
	defer disksClient.Close()

	deleteReq := &computepb.DeleteDiskRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Disk:    diskName,
	}

	deleteOp, err := disksClient.Delete(ctx, deleteReq)
	if err != nil {
		return fmt.Errorf("delete disk: %w", err)
	}
	if err = deleteOp.Wait(ctx); err != nil {
		return fmt.Errorf("delete operation failed: %w", err)
	}

	logging.Infof(ctx, "Disk %s deleted successfully.", diskName)
	return nil
}

func createSnapshotKeyLabel(key string) string {
	return createHash(key)
}

func createSnapshotName(instanceName, cacheKey, diskName string) string {
	prefix := "public"
	if strings.Contains(instanceName, "internal") {
		prefix = "internal"
	}
	return prefix + "-" + createHash(fmt.Sprintf("%s-%s-%d", cacheKey, diskName, time.Now().UnixNano()))
}

func createHash(input string) string {
	// Compute SHA-256 (32 bytes)
	hash := sha256.Sum256([]byte(input))

	// Create an encoder without padding
	// base32.StdEncoding uses A-Z and 2-7
	// WithPadding(base32.NoPadding) returns a new Encoding object
	encoder := base32.StdEncoding.WithPadding(base32.NoPadding)

	// Encode the hash and convert to lowercase
	base32Hash := encoder.EncodeToString(hash[:])
	return strings.ToLower(base32Hash)
}

func mountCleanCache(ctx context.Context, diskName string) error {
	cmd := exec.Command("sudo", "/usr/local/cipd/shared_cache/linux-amd64/mount_disk", "--mount", "--disk_name", diskName, "--logtostderr")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run shared_cache binary successfully: %w\n%s", err, filterCmdOutput(out))
	}
	logCommandOutput(ctx, cmd.String(), out)
	return nil
}

func mountExistingCacheEntry(ctx context.Context, diskName string) error {
	cmd := exec.Command("sudo", "/usr/local/cipd/shared_cache/linux-amd64/mount_disk", "--mount", "--existing", "--disk_name", diskName, "--logtostderr")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run shared_cache binary successfully: %w\n%s", err, filterCmdOutput(out))
	}
	logCommandOutput(ctx, cmd.String(), out)
	return nil
}

func unmountCacheDiskArgs(diskName string) ([]string, error) {
	if err := validateCacheDiskName(diskName); err != nil {
		return nil, err
	}
	return []string{
		"/usr/local/cipd/shared_cache/linux-amd64/mount_disk",
		"--unmount",
		"--logtostderr",
		fmt.Sprintf("--disk_name=%s", diskName),
	}, nil
}

func unmountCacheDisk(ctx context.Context, diskName string) error {
	args, err := unmountCacheDiskArgs(diskName)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "sudo", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("unmount disk: %w\n%s", err, filterCmdOutput(out))
	}
	logCommandOutput(ctx, cmd.String(), out)
	return nil
}

// glogRegex matches standard glog/google3-log lines:
// Lmmdd hh:mm:ss.uuuuuu threadid file.go:line] message
// Submatch 1: filename (without .go)
// Submatch 2: line number
// Submatch 3: raw message
var glogRegex = regexp.MustCompile(`^[IWEF]\d{4} \d{2}:\d{2}:\d{2}\.\d{6}\s+\d+\s+([^:]+)\.go:(\d+)] (.*)$`)

// getCleanLogLines parses the raw output, filters out all log_spam.go boilerplate
// and metadata, and returns a slice of clean, high-value log lines.
func getCleanLogLines(out []byte) []string {
	var cleanLines []string
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		return nil
	}

	currentFile := "" // Keep track of the file that generated the last log block

	for _, line := range strings.Split(trimmed, "\n") {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" {
			continue
		}
		matches := glogRegex.FindStringSubmatch(trimmedLine)
		if len(matches) == 4 {
			fileName := matches[1]
			lineNum := matches[2]
			message := matches[3]

			currentFile = fileName // Update the state

			// ONLY keep high-value logs from mount_disk or common
			if fileName == "mount_disk" || fileName == "common" {
				cleanLines = append(cleanLines, fmt.Sprintf("%s.go:%s] %s", fileName, lineNum, message))
			}
		} else {
			// This line has no glog header.
			// If we are currently inside a log_spam block, discard it as it is part of the multi-line spam.
			// Otherwise, keep it as it might be raw output from a subcommand (like umount).
			if currentFile != "log_spam" {
				cleanLines = append(cleanLines, trimmedLine)
			}
		}
	}
	return cleanLines
}

// filterCmdOutput parses the output of a failed command, strips out all log_spam.go
// boilerplate, and returns a clean, indented error string.
func filterCmdOutput(out []byte) string {
	lines := getCleanLogLines(out)
	var indented []string
	for _, l := range lines {
		indented = append(indented, "  "+l)
	}
	return strings.Join(indented, "\n")
}

func logCommandOutput(ctx context.Context, cmdStr string, out []byte) {
	trimmed := strings.TrimSpace(string(out))
	if trimmed == "" {
		logging.Infof(ctx, "Command %s produced no output.", cmdStr)
		return
	}
	lines := getCleanLogLines(out)
	logging.Infof(ctx, "Output of %s command:", cmdStr)
	for _, line := range lines {
		logging.Infof(ctx, "  %s", line)
	}
	if len(lines) == 0 {
		logging.Warningf(ctx, "No log messages from the mount_disk binary were found.")
	}
}

// syncFileSystem flushes all dirty filesystem buffers to disk.
func syncFileSystem(ctx context.Context) {
	logging.Infof(ctx, "Flushing filesystem buffers to disk (sync)...")
	if err := exec.Command("sync").Run(); err != nil {
		logging.Warningf(ctx, "Failed to run 'sync' command: %v. Proceeding anyway.", err)
	}
}

// isRateLimitError checks if an error indicates a GCE per-resource operation rate limit.
// GCE enforces a quota of 6 disk creation operations per Instant Snapshot per hour.
// See: https://docs.cloud.google.com/compute/docs/disks/snapshot-best-practices#freq-create-disks
func isRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	return strings.Contains(errMsg, "resource_operation_rate_exceeded") ||
		strings.Contains(errMsg, "too frequent operations")
}

// createSnapshotsFromDisk captures a disk's state into count Instant Snapshots on the same source disk.
// Creating multiple snapshot replicas increases zonal read throughput (count * 6 reads/hr),
// enabling parallel Tryjobs to load-balance across the snapshot pool without hitting GCE rate limits.
// If count < 1, defaults defensively to 1 to ensure a cache snapshot is always saved.
func createSnapshotsFromDisk(ctx context.Context, vmDetails VMDetails, diskName, cacheKey string, count int, generationID, baseCheckoutTime string) ([]string, error) {
	if count < 1 {
		count = 1
	}
	if generationID == "" {
		generationID = strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	if baseCheckoutTime == "" {
		baseCheckoutTime = strconv.FormatInt(time.Now().Unix(), 10)
	}

	instantSnapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("NewInstantSnapshotsRESTClient: %w", err)
	}
	defer instantSnapshotsClient.Close()

	sourceDiskURI := fmt.Sprintf("projects/%s/zones/%s/disks/%s", vmDetails.ProjectID, vmDetails.Zone, diskName)
	snapshotDesc := fmt.Sprintf("shared GCE cache instant snapshot for %s", cacheKey)

	var createdSnapshotNames []string
	var lastErr error
	for i := 0; i < count; i++ {
		if i > 0 {
			logging.Infof(ctx, "Waiting 30 seconds before creating snapshot %d/%d to satisfy GCE snapshot creation rate limit...", i+1, count)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(30 * time.Second):
			}
		}

		snapshotName := createSnapshotName(vmDetails.InstanceName, cacheKey, diskName)
		req := &computepb.InsertInstantSnapshotRequest{
			Project: vmDetails.ProjectID,
			Zone:    vmDetails.Zone,
			InstantSnapshotResource: &computepb.InstantSnapshot{
				Name:        &snapshotName,
				Description: &snapshotDesc,
				SourceDisk:  &sourceDiskURI,
				Labels: map[string]string{
					"builder":            createSnapshotKeyLabel(cacheKey),
					"base_checkout_time": baseCheckoutTime,
					"generation_id":      generationID,
				},
			},
		}

		const maxAttempts = 4
		snapshotCreated := false
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			if attempt > 1 {
				backoff := calculateBackoff(attempt - 1)
				logging.Warningf(ctx, "Previous attempt (%d/%d) to create snapshot %s hit rate limit (%v). Retrying in %v...",
					attempt-1, maxAttempts, snapshotName, lastErr, backoff)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(backoff):
				}
			}

			logging.Infof(ctx, "Creating instant snapshot %d/%d (%s) from disk %s (attempt %d/%d)...",
				i+1, count, snapshotName, diskName, attempt, maxAttempts)
			op, err := instantSnapshotsClient.Insert(ctx, req)
			if err != nil {
				lastErr = err
				if isRateLimitError(err) {
					continue
				}
				break
			}
			if err = op.Wait(ctx); err != nil {
				lastErr = err
				if isRateLimitError(err) {
					continue
				}
				break
			}
			logging.Infof(ctx, "Instant Snapshot %d/%d (%s) successfully created", i+1, count, snapshotName)
			snapshotCreated = true
			createdSnapshotNames = append(createdSnapshotNames, snapshotName)
			break
		}

		if !snapshotCreated {
			logging.Warningf(ctx, "Failed to create snapshot replica %d/%d (%s): %v. Attempting remaining replicas...",
				i+1, count, snapshotName, lastErr)
			continue
		}
	}

	if len(createdSnapshotNames) == 0 {
		return nil, fmt.Errorf("unable to create any instant snapshots from disk %s: %w", diskName, lastErr)
	}

	return createdSnapshotNames, nil
}

// createSnapshotsAcrossSourceDisks provisions multiple source disks and creates instant snapshots
// across all of them in parallel to multiply zonal read throughput while respecting GCE's 6 snapshot/disk/hr limit.
// Returns the total number of snapshots and source disks successfully created and retained.
func createSnapshotsAcrossSourceDisks(ctx context.Context, vmDetails VMDetails, primaryDiskName, cacheKey string, snapshotsPerDisk, sourceDisks int, generationID string) (int, int, error) {
	if snapshotsPerDisk < 1 {
		snapshotsPerDisk = 1
	}
	// maxSourceDisks is capped at 6 because secondary source disks are cloned from a single
	// seed instant snapshot on the primary disk, and GCE enforces a rate limit of at most
	// 6 disk provisions per instant snapshot per rolling 60-minute window.
	const maxSourceDisks = 6
	if sourceDisks > maxSourceDisks {
		logging.Warningf(ctx, "Requested %d source disks exceeds maximum of %d (GCE hourly clone limit per seed snapshot). Clamping to %d.",
			sourceDisks, maxSourceDisks, maxSourceDisks)
		sourceDisks = maxSourceDisks
	}
	if sourceDisks < 1 {
		sourceDisks = 1
	}

	// Fetch base_checkout_time once from primary disk
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	primaryDisk, err := disksClient.Get(ctx, &computepb.GetDiskRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Disk:    primaryDiskName,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("get primary disk %s: %w", primaryDiskName, err)
	}
	baseCheckoutTime := primaryDisk.GetLabels()["base_checkout_time"]
	if baseCheckoutTime == "" {
		baseCheckoutTime = strconv.FormatInt(time.Now().Unix(), 10)
	}

	// Create the initial snapshot from the primary disk to seed secondary disks and serve as the first replica.
	seedCreatedAt := time.Now()
	seedSnaps, err := createSnapshotsFromDisk(ctx, vmDetails, primaryDiskName, cacheKey, 1, generationID, baseCheckoutTime)
	if err != nil {
		return 0, 0, fmt.Errorf("create initial seed snapshot from primary disk %s: %w", primaryDiskName, err)
	}
	seedSnapshotName := seedSnaps[0]

	// Provision secondary source disks from the seed snapshot if multiple source disks are requested.
	var secondaryDisks []string
	for s := 1; s < sourceDisks; s++ {
		secondaryDiskName, err := getNewDiskName(vmDetails.Zone, vmDetails.InstanceName)
		if err != nil {
			logging.Warningf(ctx, "Failed to generate secondary disk name: %v. Continuing with available disks.", err)
			continue
		}
		logging.Infof(ctx, "Provisioning secondary source disk %d/%d (%s) from seed snapshot %s...",
			s+1, sourceDisks, secondaryDiskName, seedSnapshotName)
		if err := createDiskFromSnapshot(ctx, vmDetails, secondaryDiskName, seedSnapshotName, baseCheckoutTime); err != nil {
			logging.Warningf(ctx, "Failed to provision secondary source disk %s: %v. Continuing with available disks.", secondaryDiskName, err)
			continue
		}
		secondaryDisks = append(secondaryDisks, secondaryDiskName)
	}

	type snapshotJob struct {
		diskName    string
		count       int
		initialWait time.Duration
		isSecondary bool
	}

	var jobs []snapshotJob
	// The primary disk already created 1 seed snapshot (used to provision secondary disks
	// and serve as its first replica), so it only needs snapshotsPerDisk - 1 remaining snapshots
	// to reach the target replica count per disk.
	primaryRemaining := snapshotsPerDisk - 1
	if primaryRemaining > 0 {
		const minSnapshotGap = 30 * time.Second
		jobs = append(jobs, snapshotJob{
			diskName:    primaryDiskName,
			count:       primaryRemaining,
			initialWait: minSnapshotGap - time.Since(seedCreatedAt),
		})
	}
	for _, disk := range secondaryDisks {
		jobs = append(jobs, snapshotJob{
			diskName:    disk,
			count:       snapshotsPerDisk,
			isSecondary: true,
		})
	}

	var (
		wg              sync.WaitGroup
		mu              sync.Mutex
		totalCreated    = len(seedSnaps)
		successfulDisks = 1
	)

	for _, job := range jobs {
		j := job
		wg.Add(1)
		go func() {
			defer wg.Done()
			if j.initialWait > 0 {
				logging.Infof(ctx, "Waiting %v before creating remaining snapshot(s) on disk %s to satisfy GCE snapshot creation rate limit...",
					j.initialWait.Truncate(time.Millisecond), j.diskName)
				select {
				case <-ctx.Done():
					return
				case <-time.After(j.initialWait):
				}
			}
			logging.Infof(ctx, "Creating %d snapshot(s) from disk %s...", j.count, j.diskName)
			snaps, err := createSnapshotsFromDisk(ctx, vmDetails, j.diskName, cacheKey, j.count, generationID, baseCheckoutTime)
			if err != nil || len(snaps) == 0 {
				logging.Warningf(ctx, "Failed to create snapshots from disk %s: %v", j.diskName, err)
				if j.isSecondary {
					logging.Infof(ctx, "Deleting orphaned secondary disk %s...", j.diskName)
					if delErr := deleteDisk(ctx, vmDetails, j.diskName); delErr != nil {
						logging.Warningf(ctx, "Failed to delete orphaned secondary disk %s: %v", j.diskName, delErr)
					}
				}
				return
			}
			mu.Lock()
			totalCreated += len(snaps)
			if j.isSecondary {
				successfulDisks++
			}
			mu.Unlock()
		}()
	}

	wg.Wait()
	return totalCreated, successfulDisks, nil
}

// createDiskFromSnapshot provisions a new zonal disk prepopulated with data from an Instant Snapshot.
// If GCE quota or rate limits are encountered, it fails fast so the caller (mount_cache) can immediately
// try another snapshot replica in the pool without delay.
func createDiskFromSnapshot(ctx context.Context, vmDetails VMDetails, diskName, snapshotName, baseCheckoutTime string) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewInstantSnapshotsRESTClient: %w", err)
	}
	defer snapshotsClient.Close()

	config, err := getDiskConfig(vmDetails)
	if err != nil {
		return fmt.Errorf("get disk config: %w", err)
	}

	if config.ClampedToMin {
		logging.Infof(ctx, "Calculated cache disk size %d GB (%d GB target - %d GB attached) is below minimum cache disk size %d GB; clamping cache disk to %d GB floor.",
			config.TargetTotalGB-config.AttachedPDSSDSizeGB, config.TargetTotalGB, config.AttachedPDSSDSizeGB, config.MinFloorGB, config.SizeGB)
	}
	logging.Infof(ctx, "Target cache disk config before snapshot sizing: size=%d GB, type=%s (machine=%s, cores=%d, attached_pd_ssd=%d GB, min_floor=%d GB)",
		config.SizeGB, config.Type, vmDetails.MachineFamily, vmDetails.Cores, vmDetails.AttachedPDSSDSizeGB, config.MinFloorGB)

	snapReq := &computepb.GetInstantSnapshotRequest{
		Project:         vmDetails.ProjectID,
		Zone:            vmDetails.Zone,
		InstantSnapshot: snapshotName,
	}
	snap, err := snapshotsClient.Get(ctx, snapReq)
	if err != nil {
		return fmt.Errorf("failed to get instant snapshot %s: %w", snapshotName, err)
	}

	// GCP restricts creating a disk smaller than the source snapshot it is cloned from.
	// If the snapshot is larger than our optimal performance configuration, we MUST
	// upscale the provisioned disk size to match the snapshot size.
	if snap.GetDiskSizeGb() > config.SizeGB {
		logging.Infof(ctx, "Upscaling cache disk from optimal size %d GB to past cache snapshot size %d GB to maintain size congruency with the source snapshot (satisfying GCP Instant Snapshot requirements)", config.SizeGB, snap.GetDiskSizeGb())
		config.SizeGB = snap.GetDiskSizeGb()
	}

	logging.Infof(ctx, "Provisioning cache disk %s from snapshot %s: size=%d GB, type=%s", diskName, snapshotName, config.SizeGB, config.Type)

	// Instant Snapshots are zonal resources (unlike standard snapshots which are global)
	sourceSnapshotURI := fmt.Sprintf("projects/%s/zones/%s/instantSnapshots/%s", vmDetails.ProjectID, vmDetails.Zone, snapshotName)
	diskTypeURI := fmt.Sprintf("projects/%s/zones/%s/diskTypes/%s", vmDetails.ProjectID, vmDetails.Zone, config.Type)

	disk := &computepb.Disk{
		Name:                  &diskName,
		Type:                  &diskTypeURI,
		SizeGb:                &config.SizeGB,
		SourceInstantSnapshot: &sourceSnapshotURI,
		Labels: map[string]string{
			"base_checkout_time": baseCheckoutTime,
		},
	}
	if config.ProvisionedIOPS > 0 {
		disk.ProvisionedIops = &config.ProvisionedIOPS
	}
	if config.ProvisionedThroughput > 0 {
		disk.ProvisionedThroughput = &config.ProvisionedThroughput
	}

	req := &computepb.InsertDiskRequest{
		Project:      vmDetails.ProjectID,
		Zone:         vmDetails.Zone,
		DiskResource: disk,
	}

	logging.Infof(ctx, "Provisioning disk %s from instant snapshot %s...", diskName, snapshotName)
	op, err := disksClient.Insert(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to insert disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for disk provisioning: %w", err)
	}
	logging.Infof(ctx, "Disk %s successfully created instantly with zero lazy hydration penalty", diskName)
	return nil
}

// calculateBackoff computes a jittered exponential backoff for a retry attempt (1-indexed).
// e.g. Attempt 1: 2-5s, Attempt 2: 4-7s, Attempt 3: 8-11s.
func calculateBackoff(attempt int) time.Duration {
	return time.Duration((1<<(attempt-1))*2000+rand.Intn(3000)) * time.Millisecond
}

// getMaxCacheAge returns the appropriate maximum cache age based on whether the VM is a postsubmit or presubmit instance.
func getMaxCacheAge(ctx context.Context, instanceName string) time.Duration {
	if isPostsubmit(ctx, instanceName) {
		return CICacheMaxAge
	}
	return TryCacheMaxAge
}

// formatCacheKeyFilter formats a GCE label filter string for Instant Snapshots matching the cache key.
func formatCacheKeyFilter(cacheKey string) string {
	return fmt.Sprintf(`labels.builder="%s"`, createSnapshotKeyLabel(cacheKey))
}

// isSnapshotValid validates that an instant snapshot has a valid base_checkout_time label
// younger than maxAge and a valid RFC3339 creation timestamp.
func isSnapshotValid(ctx context.Context, snap *computepb.InstantSnapshot, maxAge time.Duration, zone string) bool {
	baseCheckoutTime := snap.GetLabels()["base_checkout_time"]
	if baseCheckoutTime == "" {
		logging.Warningf(ctx, "Snapshot %s in zone %s missing base_checkout_time label, skipping", snap.GetName(), zone)
		return false
	}
	timeInt, err := strconv.ParseInt(baseCheckoutTime, 10, 64)
	if err != nil {
		logging.Warningf(ctx, "Snapshot %s in zone %s has invalid base_checkout_time %q, skipping", snap.GetName(), zone, baseCheckoutTime)
		return false
	}
	if time.Since(time.Unix(timeInt, 0)) > maxAge {
		logging.Infof(ctx, "Snapshot %s in zone %s base_checkout_time is older than %v, skipping", snap.GetName(), zone, maxAge)
		return false
	}
	if _, err := time.Parse(time.RFC3339, snap.GetCreationTimestamp()); err != nil {
		logging.Warningf(ctx, "Snapshot %s in zone %s has invalid creation timestamp %q, skipping", snap.GetName(), zone, snap.GetCreationTimestamp())
		return false
	}
	return true
}

// getValidInstantSnapshots fetches all valid instant snapshots for the given cache key in the VM's zone,
// sorted by creation timestamp descending.
func getValidInstantSnapshots(ctx context.Context, vmDetails VMDetails, cacheKey string) ([]*computepb.InstantSnapshot, error) {
	client, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("NewInstantSnapshotsRESTClient: %w", err)
	}
	defer client.Close()

	maxCacheAge := getMaxCacheAge(ctx, vmDetails.InstanceName)
	filter := formatCacheKeyFilter(cacheKey)
	req := &computepb.ListInstantSnapshotsRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Filter:  &filter,
	}
	it := client.List(ctx, req)

	var validSnapshots []*computepb.InstantSnapshot
	for {
		resp, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("unable to list instant snapshots: %w", err)
		}

		if !isSnapshotValid(ctx, resp, maxCacheAge, vmDetails.Zone) {
			continue
		}

		validSnapshots = append(validSnapshots, resp)
	}

	if len(validSnapshots) == 0 {
		return nil, fmt.Errorf("no valid instant snapshots found for key %s in zone %s", cacheKey, vmDetails.Zone)
	}

	sortSnapshots(validSnapshots)
	return validSnapshots, nil
}

// getLatestInstantSnapshot fetches the newest instant snapshot for the given cache key.
func getLatestInstantSnapshot(ctx context.Context, vmDetails VMDetails, cacheKey string) (string, string, error) {
	snaps, err := getValidInstantSnapshots(ctx, vmDetails, cacheKey)
	if err != nil {
		return "", "", err
	}
	return snaps[0].GetName(), snaps[0].GetLabels()["base_checkout_time"], nil
}

// sortSnapshots sorts slice of InstantSnapshot by CreationTimestamp descending.
func sortSnapshots(snaps []*computepb.InstantSnapshot) {
	slices.SortFunc(snaps, func(a, b *computepb.InstantSnapshot) int {
		// Reverse the arguments for descending order.
		return compareTimestamps(b.GetCreationTimestamp(), a.GetCreationTimestamp())
	})
}

// getNewestSnapshotTimestamp parses and returns the creation timestamp of the first snapshot in the sorted slice.
func getNewestSnapshotTimestamp(snapshots []*computepb.InstantSnapshot) (time.Time, bool) {
	if len(snapshots) == 0 {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, snapshots[0].GetCreationTimestamp())
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// hasNewerSnapshotGeneration checks whether freshSnapshots contains a snapshot
// created strictly after previousNewestTime.
func hasNewerSnapshotGeneration(freshSnapshots []*computepb.InstantSnapshot, previousNewestTime time.Time) bool {
	latestTimestamp, ok := getNewestSnapshotTimestamp(freshSnapshots)
	if !ok {
		return false
	}
	return latestTimestamp.After(previousNewestTime)
}

// groupSnapshotsByGeneration groups snapshots into generations based on their generation_id label
// (or falling back to source disk for legacy snapshots), preserving descending chronological order.
func groupSnapshotsByGeneration(snaps []*computepb.InstantSnapshot) [][]*computepb.InstantSnapshot {
	// Ensure snapshots are sorted descending by creation timestamp regardless of caller ordering.
	sorted := make([]*computepb.InstantSnapshot, len(snaps))
	copy(sorted, snaps)
	sortSnapshots(sorted)

	var generations [][]*computepb.InstantSnapshot
	seenGenerations := make(map[string]int)

	for _, snap := range sorted {
		creationTimestamp := snap.GetCreationTimestamp()
		if creationTimestamp == "" {
			continue
		}
		if _, err := time.Parse(time.RFC3339, creationTimestamp); err != nil {
			continue
		}

		genKey := snap.GetLabels()["generation_id"]
		if genKey == "" {
			genKey = snap.GetSourceDisk()
			if genKey == "" {
				genKey = creationTimestamp
			}
		}

		if idx, exists := seenGenerations[genKey]; exists {
			generations[idx] = append(generations[idx], snap)
		} else {
			seenGenerations[genKey] = len(generations)
			generations = append(generations, []*computepb.InstantSnapshot{snap})
		}
	}
	return generations
}

// maxGenerationReplicas returns the maximum replica count across generations.
func maxGenerationReplicas(generations [][]*computepb.InstantSnapshot) int {
	maxReplicas := 0
	for _, pool := range generations {
		if len(pool) > maxReplicas {
			maxReplicas = len(pool)
		}
	}
	return maxReplicas
}

// isGenerationInProgress reports whether pool appears to be a cache generation
// that is still actively being populated by create-cache-entry. A generation is
// considered in progress when it has fewer replicas than the largest available
// generation for the same key (or only a single seed snapshot) and its most
// recent snapshot was created within InProgressGenerationMaxIdle.
func isGenerationInProgress(pool []*computepb.InstantSnapshot, maxReplicas int, now time.Time) bool {
	if len(pool) == 0 || (len(pool) >= maxReplicas && len(pool) > 1) {
		return false
	}
	newestTime, ok := getNewestSnapshotTimestamp(pool)
	if !ok {
		return false
	}
	return now.Sub(newestTime) < InProgressGenerationMaxIdle
}

// isGenerationSpinningUp reports whether pool is in the early spin-up phase of
// create-cache-entry (having only a single seed snapshot or strictly fewer than
// half of maxReplicas, with its newest snapshot created within
// InProgressGenerationMaxIdle). Generations in this phase are retained by
// delete-old-cache-entries without evicting completed generations.
func isGenerationSpinningUp(pool []*computepb.InstantSnapshot, maxReplicas int, now time.Time) bool {
	if len(pool) > 1 && len(pool)*2 >= maxReplicas {
		return false
	}
	return isGenerationInProgress(pool, maxReplicas, now)
}

// isGenerationComplete reports whether pool is a complete (or mostly complete
// and quiescent) snapshot generation suitable for primary mount attempts.
// Generations that are still actively being created or that stopped with
// strictly fewer than half of maxReplicas are considered incomplete so
// mount-cache prefers full generations first.
func isGenerationComplete(pool []*computepb.InstantSnapshot, maxReplicas int, now time.Time) bool {
	if len(pool) == 0 {
		return false
	}
	if len(pool) >= maxReplicas && !isGenerationInProgress(pool, maxReplicas, now) {
		return true
	}
	if isGenerationInProgress(pool, maxReplicas, now) {
		return false
	}
	return len(pool)*2 >= maxReplicas
}

// selectGenerationsForMount groups snapshots into generations and orders up to
// maxGenLimit of them for mount-cache. Complete generations (newest first) are
// ordered ahead of incomplete/in-progress generations (ordered by replica count
// descending then newest first) so concurrent builds do not dogpile a brand-new
// 1-snapshot seed generation while a full generation is available, and still
// reach complete generations when multiple builds are mid-create-cache-entry.
func selectGenerationsForMount(snapshots []*computepb.InstantSnapshot, maxGenLimit int, now time.Time) [][]*computepb.InstantSnapshot {
	if maxGenLimit <= 0 {
		maxGenLimit = DefaultMaxRetainedGenerations
	}
	generations := groupSnapshotsByGeneration(snapshots)
	if len(generations) <= 1 {
		return generations
	}

	maxReplicas := maxGenerationReplicas(generations)
	var complete, incomplete [][]*computepb.InstantSnapshot
	for _, pool := range generations {
		if isGenerationComplete(pool, maxReplicas, now) {
			complete = append(complete, pool)
		} else {
			incomplete = append(incomplete, pool)
		}
	}

	slices.SortStableFunc(incomplete, func(a, b []*computepb.InstantSnapshot) int {
		return cmp.Compare(len(b), len(a))
	})

	ordered := append(complete, incomplete...)
	if len(ordered) > maxGenLimit {
		ordered = ordered[:maxGenLimit]
	}
	return ordered
}

// compareTimestamps compares two RFC3339 timestamps.
// Returns > 0 if t1 is after t2, < 0 if t1 is before t2, 0 if equal.
func compareTimestamps(t1, t2 string) int {
	time1, _ := time.Parse(time.RFC3339, t1)
	time2, _ := time.Parse(time.RFC3339, t2)
	// The timestamps should always parse since they are validated in the cleanupZoneSnapshots function.
	return time1.Compare(time2)
}

// extractDiskName extracts the disk name from a GCE disk URI.
func extractDiskName(uri string) string {
	parts := strings.Split(uri, "/")
	return parts[len(parts)-1]
}

// extractZoneName extracts the zone name from a GCE zone URI or key.
func extractZoneName(uri string) string {
	parts := strings.Split(uri, "/")
	return parts[len(parts)-1]
}

func deleteOldCacheEntries(ctx context.Context, project string, targetZones []string, keyFilter string, maxRetainedGenerations int) error {
	if len(targetZones) > 0 {
		return deleteOldCacheEntriesInZones(ctx, project, targetZones, keyFilter, maxRetainedGenerations)
	}
	return deleteOldCacheEntriesAggregated(ctx, project, keyFilter, maxRetainedGenerations)
}

func deleteOldCacheEntriesInZones(ctx context.Context, project string, zones []string, keyFilter string, maxRetainedGenerations int) error {
	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := "labels.builder:*"
	if keyFilter != "" {
		filter = formatCacheKeyFilter(keyFilter)
	}

	for _, zone := range zones {
		req := &computepb.ListInstantSnapshotsRequest{
			Project: project,
			Zone:    zone,
			Filter:  &filter,
		}

		it := snapshotsClient.List(ctx, req)
		var snapshots []*computepb.InstantSnapshot
		for {
			snap, err := it.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				logging.Errorf(ctx, "Failed to list instant snapshots in zone %s: %v", zone, err)
				break
			}
			snapshots = append(snapshots, snap)
		}

		if len(snapshots) > 0 {
			logging.Infof(ctx, "Found %d snapshots in zone %s", len(snapshots), zone)
			if err := cleanupZoneSnapshots(ctx, project, zone, snapshots, keyFilter, maxRetainedGenerations); err != nil {
				logging.Errorf(ctx, "Failed to cleanup zone %s: %v", zone, err)
			}
		}
	}

	return nil
}

func deleteOldCacheEntriesAggregated(ctx context.Context, project string, keyFilter string, maxRetainedGenerations int) error {
	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := "labels.builder:*"
	if keyFilter != "" {
		filter = formatCacheKeyFilter(keyFilter)
	}

	req := &computepb.AggregatedListInstantSnapshotsRequest{
		Project: project,
		Filter:  &filter,
	}

	it := snapshotsClient.AggregatedList(ctx, req)

	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("list aggregated instant snapshots: %w", err)
		}

		zoneName := extractZoneName(pair.Key)
		if zoneName == "" {
			continue
		}

		snapshots := pair.Value.InstantSnapshots
		if len(snapshots) == 0 {
			continue
		}

		logging.Infof(ctx, "Found %d snapshots in zone %s", len(snapshots), zoneName)
		if err := cleanupZoneSnapshots(ctx, project, zoneName, snapshots, keyFilter, maxRetainedGenerations); err != nil {
			logging.Errorf(ctx, "Failed to cleanup zone %s: %v", zoneName, err)
		}
	}

	return nil
}

// findOldGenerationDisksToDelete identifies source disks belonging to generations older
// than maxRetainedGenerations for each cache key matching keyFilter.
func findOldGenerationDisksToDelete(ctx context.Context, zone string, snapshots []*computepb.InstantSnapshot, keyFilter string, maxRetainedGenerations int) []string {
	return findOldGenerationDisksToDeleteAt(ctx, zone, snapshots, keyFilter, maxRetainedGenerations, time.Now())
}

func findOldGenerationDisksToDeleteAt(ctx context.Context, zone string, snapshots []*computepb.InstantSnapshot, keyFilter string, maxRetainedGenerations int, now time.Time) []string {
	if maxRetainedGenerations <= 0 {
		maxRetainedGenerations = DefaultMaxRetainedGenerations
	}

	snapshotsByKey := make(map[string][]*computepb.InstantSnapshot)
	var expectedKeyLabel string
	if keyFilter != "" {
		expectedKeyLabel = createSnapshotKeyLabel(keyFilter)
	}
	for _, resp := range snapshots {
		keyLabel := resp.GetLabels()["builder"]
		if keyLabel != "" {
			if keyFilter != "" && keyLabel != expectedKeyLabel {
				continue
			}
			_, err := time.Parse(time.RFC3339, resp.GetCreationTimestamp())
			if err != nil {
				logging.Errorf(ctx, "Zone %s: Failed to parse creation timestamp %q for snapshot %s: %v. Skipping.",
					zone, resp.GetCreationTimestamp(), resp.GetName(), err)
				continue
			}
			snapshotsByKey[keyLabel] = append(snapshotsByKey[keyLabel], resp)
		}
	}

	var disksToDelete []string
	seenDisks := make(map[string]bool)

	for _, keyLabel := range slices.Sorted(maps.Keys(snapshotsByKey)) {
		snaps := snapshotsByKey[keyLabel]
		generations := groupSnapshotsByGeneration(snaps)
		if len(generations) <= maxRetainedGenerations {
			logging.Infof(ctx, "Zone %s: Cache key %s has %d generation(s) (<= maxRetainedGenerations %d). No cleanup needed.",
				zone, keyLabel, len(generations), maxRetainedGenerations)
			continue
		}

		maxReplicas := maxGenerationReplicas(generations)
		var settled, inProgress [][]*computepb.InstantSnapshot
		for _, gen := range generations {
			if isGenerationSpinningUp(gen, maxReplicas, now) {
				inProgress = append(inProgress, gen)
			} else {
				settled = append(settled, gen)
			}
		}

		if len(inProgress) > 0 {
			logging.Infof(ctx, "Zone %s: Cache key %s has %d in-progress generation(s); retaining without counting toward maxRetainedGenerations (%d).",
				zone, keyLabel, len(inProgress), maxRetainedGenerations)
		}

		if len(settled) <= maxRetainedGenerations {
			logging.Infof(ctx, "Zone %s: Cache key %s has %d settled generation(s) (<= maxRetainedGenerations %d). No cleanup needed.",
				zone, keyLabel, len(settled), maxRetainedGenerations)
			continue
		}

		logging.Infof(ctx, "Zone %s: Cache key %s has %d settled generations. Retaining newest %d generations.",
			zone, keyLabel, len(settled), maxRetainedGenerations)

		retainedDisks := make(map[string]bool)
		for _, keptGen := range append(inProgress, settled[:maxRetainedGenerations]...) {
			for _, snap := range keptGen {
				if diskName := extractDiskName(snap.GetSourceDisk()); diskName != "" {
					retainedDisks[diskName] = true
				}
			}
		}

		for _, oldGen := range settled[maxRetainedGenerations:] {
			for _, snap := range oldGen {
				sourceDiskURI := snap.GetSourceDisk()
				if sourceDiskURI == "" {
					logging.Warningf(ctx, "Generation snapshot %s has no source disk", snap.GetName())
					continue
				}
				diskName := extractDiskName(sourceDiskURI)
				if diskName != "" && !retainedDisks[diskName] && !seenDisks[diskName] {
					seenDisks[diskName] = true
					logging.Infof(ctx, "Marking old generation source disk %s (from snapshot %s, created %s) for deletion",
						diskName, snap.GetName(), snap.GetCreationTimestamp())
					disksToDelete = append(disksToDelete, diskName)
				}
			}
		}
	}

	return disksToDelete
}

func cleanupZoneSnapshots(ctx context.Context, project, zone string, snapshots []*computepb.InstantSnapshot, keyFilter string, maxRetainedGenerations int) error {
	disksToDelete := findOldGenerationDisksToDelete(ctx, zone, snapshots, keyFilter, maxRetainedGenerations)
	if len(disksToDelete) == 0 {
		logging.Infof(ctx, "No old cache entries to delete in zone %s.", zone)
		return nil
	}

	vmDetails := VMDetails{
		ProjectID: project,
		Zone:      zone,
	}

	for _, diskName := range disksToDelete {
		logging.Infof(ctx, "Deleting disk %s in zone %s...", diskName, zone)
		if err := deleteDisk(ctx, vmDetails, diskName); err != nil {
			logging.Warningf(ctx, "Could not delete old source disk %s (may have already been deleted): %v", diskName, err)
		} else {
			logging.Infof(ctx, "Successfully deleted disk %s", diskName)
		}
	}

	return nil
}

// getValidSnapshotZones searches for all zones containing a valid instant snapshot for the given
// cacheKey across the specified zones. If targetZones is empty, it searches all zones.
// Returns a sorted list of unique zone names with valid snapshots younger than maxAge.
func getValidSnapshotZones(ctx context.Context, project string, targetZones []string, cacheKey string, maxAge time.Duration) ([]string, error) {
	if maxAge <= 0 {
		// TryCacheMaxAge is the hard upper bound for cache validity.
		// Any snapshot older than this is considered completely expired.
		maxAge = TryCacheMaxAge
	}

	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := formatCacheKeyFilter(cacheKey)

	validZonesSet := make(map[string]bool)

	checkSnapshot := func(snap *computepb.InstantSnapshot, zoneName string) {
		if isSnapshotValid(ctx, snap, maxAge, zoneName) {
			validZonesSet[zoneName] = true
		}
	}

	if len(targetZones) > 0 {
		for _, zone := range targetZones {
			req := &computepb.ListInstantSnapshotsRequest{
				Project: project,
				Zone:    zone,
				Filter:  &filter,
			}
			it := snapshotsClient.List(ctx, req)
			for {
				snap, err := it.Next()
				if err == iterator.Done {
					break
				}
				if err != nil {
					logging.Warningf(ctx, "Failed to list instant snapshots in zone %s: %v", zone, err)
					break
				}
				checkSnapshot(snap, zone)
			}
		}
	} else {
		req := &computepb.AggregatedListInstantSnapshotsRequest{
			Project: project,
			Filter:  &filter,
		}
		it := snapshotsClient.AggregatedList(ctx, req)
		for {
			pair, err := it.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("list aggregated instant snapshots: %w", err)
			}
			zoneName := extractZoneName(pair.Key)
			if zoneName == "" {
				continue
			}
			for _, snap := range pair.Value.InstantSnapshots {
				checkSnapshot(snap, zoneName)
			}
		}
	}

	var validZones []string
	for z := range validZonesSet {
		validZones = append(validZones, z)
	}
	slices.Sort(validZones)
	return validZones, nil
}

// getLatestSnapshotZone searches for the newest instant snapshot for the given
// cacheKey across the specified zones. If targetZones is empty, it searches all zones.
// Returns the zone of the newest snapshot younger than maxAge, otherwise returns an empty string.
func getLatestSnapshotZone(ctx context.Context, project string, targetZones []string, cacheKey string, maxAge time.Duration) (string, error) {
	if maxAge <= 0 {
		maxAge = TryCacheMaxAge
	}

	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := formatCacheKeyFilter(cacheKey)

	var latestZone string
	var latestTime time.Time

	checkSnapshot := func(snap *computepb.InstantSnapshot, zoneName string) {
		if !isSnapshotValid(ctx, snap, maxAge, zoneName) {
			return
		}
		parsedTime, _ := time.Parse(time.RFC3339, snap.GetCreationTimestamp())
		if parsedTime.After(latestTime) {
			logging.Infof(ctx, "Newer snapshot %s in zone %s (creation: %v) found (old latest: %v, zone: %s)", snap.GetName(), zoneName, parsedTime, latestTime, latestZone)
			latestTime = parsedTime
			latestZone = zoneName
		}
	}

	if len(targetZones) > 0 {
		for _, zone := range targetZones {
			req := &computepb.ListInstantSnapshotsRequest{
				Project: project,
				Zone:    zone,
				Filter:  &filter,
			}
			it := snapshotsClient.List(ctx, req)
			for {
				snap, err := it.Next()
				if err == iterator.Done {
					break
				}
				if err != nil {
					logging.Warningf(ctx, "Failed to list instant snapshots in zone %s: %v", zone, err)
					break
				}
				checkSnapshot(snap, zone)
			}
		}
	} else {
		req := &computepb.AggregatedListInstantSnapshotsRequest{
			Project: project,
			Filter:  &filter,
		}
		it := snapshotsClient.AggregatedList(ctx, req)
		for {
			pair, err := it.Next()
			if err == iterator.Done {
				break
			}
			if err != nil {
				return "", fmt.Errorf("list aggregated instant snapshots: %w", err)
			}
			zoneName := extractZoneName(pair.Key)
			if zoneName == "" {
				continue
			}
			for _, snap := range pair.Value.InstantSnapshots {
				checkSnapshot(snap, zoneName)
			}
		}
	}

	return latestZone, nil
}

// findOrphanedCacheDisksToDelete identifies unattached cache-disk-* disks that are not
// referenced as the source disk of any active instant snapshot and are older than minAge.
func findOrphanedCacheDisksToDelete(
	ctx context.Context,
	zone string,
	disks []*computepb.Disk,
	activeSnapshots []*computepb.InstantSnapshot,
	minAge time.Duration,
) []string {
	if minAge <= 0 {
		minAge = DefaultOrphanDiskMinAge
	}

	activeSourceDisks := make(map[string]bool)
	for _, snap := range activeSnapshots {
		if src := snap.GetSourceDisk(); src != "" {
			activeSourceDisks[extractDiskName(src)] = true
		}
	}

	var orphansToDelete []string
	now := time.Now()

	for _, d := range disks {
		name := d.GetName()
		if !strings.HasPrefix(name, "cache-disk-") {
			continue
		}
		if d.GetStatus() != "READY" {
			continue
		}
		if len(d.GetUsers()) > 0 {
			continue
		}
		if activeSourceDisks[name] {
			continue
		}

		creationTS := d.GetCreationTimestamp()
		t, err := time.Parse(time.RFC3339, creationTS)
		if err != nil {
			logging.Warningf(ctx, "Zone %s: Failed to parse creation timestamp %q for disk %s: %v. Skipping.",
				zone, creationTS, name, err)
			continue
		}

		if now.Sub(t) > minAge {
			logging.Infof(ctx, "Zone %s: Found orphaned cache disk %s (created %s, age %v > %v)",
				zone, name, creationTS, now.Sub(t).Truncate(time.Second), minAge)
			orphansToDelete = append(orphansToDelete, name)
		}
	}

	slices.Sort(orphansToDelete)
	return orphansToDelete
}

// sweepCandidateDisksInZone checks candidate disks in the specified zone against active instant snapshots and deletes orphans.
func sweepCandidateDisksInZone(ctx context.Context, snapshotsClient *compute.InstantSnapshotsClient, project, zone string, candidateDisks []*computepb.Disk, minAge time.Duration) error {
	if snapshotsClient == nil {
		var err error
		snapshotsClient, err = compute.NewInstantSnapshotsRESTClient(ctx)
		if err != nil {
			return fmt.Errorf("failed to create instant snapshots client: %w", err)
		}
		defer snapshotsClient.Close()
	}

	snapReq := &computepb.ListInstantSnapshotsRequest{
		Project: project,
		Zone:    zone,
	}
	snapIt := snapshotsClient.List(ctx, snapReq)
	var activeSnapshots []*computepb.InstantSnapshot
	for {
		snap, err := snapIt.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to list instant snapshots in zone %s: %w", zone, err)
		}
		activeSnapshots = append(activeSnapshots, snap)
	}

	orphans := findOrphanedCacheDisksToDelete(ctx, zone, candidateDisks, activeSnapshots, minAge)
	if len(orphans) == 0 {
		logging.Infof(ctx, "Zone %s: No orphaned cache disks found (checked %d candidate disk(s) against %d snapshot(s)).",
			zone, len(candidateDisks), len(activeSnapshots))
		return nil
	}

	logging.Infof(ctx, "Zone %s: Found %d orphaned cache disk(s) to delete.", zone, len(orphans))
	vmDetails := VMDetails{
		ProjectID: project,
		Zone:      zone,
	}
	for _, diskName := range orphans {
		logging.Infof(ctx, "Zone %s: Deleting orphaned disk %s...", zone, diskName)
		if err := deleteDisk(ctx, vmDetails, diskName); err != nil {
			logging.Warningf(ctx, "Zone %s: Could not delete orphaned disk %s: %v", zone, diskName, err)
		} else {
			logging.Infof(ctx, "Zone %s: Successfully deleted orphaned disk %s", zone, diskName)
		}
	}
	return nil
}

// sweepOrphanedCacheDisksInZone queries candidate disks in a single zone and deletes orphans.
func sweepOrphanedCacheDisksInZone(ctx context.Context, disksClient *compute.DisksClient, snapshotsClient *compute.InstantSnapshotsClient, project, zone string, minAge time.Duration) error {
	if disksClient == nil {
		var err error
		disksClient, err = compute.NewDisksRESTClient(ctx)
		if err != nil {
			return fmt.Errorf("failed to create disks client: %w", err)
		}
		defer disksClient.Close()
	}

	filter := "name = \"cache-disk-*\" AND status = \"READY\""
	diskReq := &computepb.ListDisksRequest{
		Project: project,
		Zone:    zone,
		Filter:  &filter,
	}
	diskIt := disksClient.List(ctx, diskReq)
	var candidateDisks []*computepb.Disk
	for {
		disk, err := diskIt.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to list candidate disks in zone %s: %w", zone, err)
		}
		candidateDisks = append(candidateDisks, disk)
	}

	return sweepCandidateDisksInZone(ctx, snapshotsClient, project, zone, candidateDisks, minAge)
}

// sweepOrphanedCacheDisksInZones sweeps orphaned cache disks across an explicit list of zones.
func sweepOrphanedCacheDisksInZones(ctx context.Context, project string, zones []string, minAge time.Duration) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create disks client: %w", err)
	}
	defer disksClient.Close()

	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	for _, zone := range zones {
		if err := sweepOrphanedCacheDisksInZone(ctx, disksClient, snapshotsClient, project, zone, minAge); err != nil {
			logging.Errorf(ctx, "Failed to sweep orphaned cache disks in zone %s: %v", zone, err)
		}
	}
	return nil
}

// sweepOrphanedCacheDisksAggregated dynamically discovers and sweeps candidate cache disks across all zones in the project.
func sweepOrphanedCacheDisksAggregated(ctx context.Context, project string, minAge time.Duration) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create disks client: %w", err)
	}
	defer disksClient.Close()

	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := "name = \"cache-disk-*\" AND status = \"READY\""
	req := &computepb.AggregatedListDisksRequest{
		Project: project,
		Filter:  &filter,
	}
	it := disksClient.AggregatedList(ctx, req)
	for {
		pair, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("list aggregated disks: %w", err)
		}

		zoneName := extractZoneName(pair.Key)
		if zoneName == "" {
			continue
		}

		candidateDisks := pair.Value.Disks
		if len(candidateDisks) == 0 {
			continue
		}

		if err := sweepCandidateDisksInZone(ctx, snapshotsClient, project, zoneName, candidateDisks, minAge); err != nil {
			logging.Errorf(ctx, "Failed to sweep orphaned cache disks in zone %s: %v", zoneName, err)
		}
	}
	return nil
}

// sweepOrphanedCacheDisks sweeps orphaned cache disks across targetZones (or dynamically across all zones in the project if empty).
func sweepOrphanedCacheDisks(ctx context.Context, project string, targetZones []string, minAge time.Duration) error {
	if len(targetZones) > 0 {
		return sweepOrphanedCacheDisksInZones(ctx, project, targetZones, minAge)
	}
	return sweepOrphanedCacheDisksAggregated(ctx, project, minAge)
}
