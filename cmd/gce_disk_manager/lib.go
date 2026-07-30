// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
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

	machineFamily, err := getMachineFamily(ctx)
	if err != nil {
		return nil, fmt.Errorf("get machine family: %w", err)
	}
	logging.Infof(ctx, "Machine family is: %s.", machineFamily)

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

	return &VMDetails{
		ProjectID:     projectID,
		Zone:          zone,
		InstanceName:  instanceName,
		MachineFamily: machineFamily,
	}, nil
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

// getMachineFamily detects the machine family (e.g. "n2", "c4") from the metadata server.
func getMachineFamily(ctx context.Context) (string, error) {
	if !metadata.OnGCE() {
		return "", fmt.Errorf("not running on Google Cloud Compute Engine")
	}
	// Bypass the LUCI local proxy as it may stub out machine-type.
	machineType, err := getRealMetadata(ctx, "instance/machine-type")
	if err != nil {
		return "", fmt.Errorf("get machine type from metadata: %w", err)
	}
	// machineType is like "projects/123456789/machineTypes/n2-standard-8"
	parts := strings.Split(machineType, "/")
	machineTypeName := parts[len(parts)-1] // e.g. "n2-standard-8"

	familyParts := strings.Split(machineTypeName, "-")
	return familyParts[0], nil
}

// DiskConfig defines the provisioning parameters for the cache disk.
type DiskConfig struct {
	// Type is the GCE disk type (e.g., "pd-ssd", "hyperdisk-balanced").
	Type string
	// SizeGB is the size of the disk in Gigabytes.
	SizeGB int64
	// ProvisionedIOPS is the provisioned IOPS (only applicable for Hyperdisks).
	ProvisionedIOPS int64
	// ProvisionedThroughput is the provisioned throughput in MB/s (only applicable for Hyperdisks).
	ProvisionedThroughput int64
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
	case "n2":
		return &DiskConfig{
			Type:   "pd-ssd",
			SizeGB: PersistentDiskSizeGB,
		}, nil
	default:
		return nil, fmt.Errorf("unknown or unsupported machine family type: %q", vmDetails.MachineFamily)
	}
}

// getNewDiskName generates a unique disk name and writes it to a file.
func getNewDiskName(zone, instanceName string) (string, error) {
	_, after, found := strings.Cut(instanceName, zone+"-")
	if !found {
		return "", fmt.Errorf("zone %s not found in instance name %s", zone, instanceName)
	}
	prefix := "public"
	if strings.Contains(instanceName, "internal") {
		prefix = "internal"
	}
	diskName := fmt.Sprintf("cache-disk-%s-%s-%d", prefix, after, time.Now().Unix())
	if err := os.WriteFile("gce_disk_manager_disk_name.txt", []byte(diskName), 0644); err != nil {
		return "", fmt.Errorf("save disk name: %w", err)
	}
	return diskName, nil
}

// getCurrentDiskName dynamically discovers the name of the cache disk
// attached to the current VM by inspecting the local /dev/disk/by-id/ directory.
// This avoids needing the GCE 'compute.instances.get' IAM permission.
func getCurrentDiskName() (string, error) {
	files, err := os.ReadDir("/dev/disk/by-id")
	if err != nil {
		return "", fmt.Errorf("unable to read /dev/disk/by-id: %w", err)
	}

	for _, file := range files {
		name := file.Name()
		if strings.HasPrefix(name, "google-cache-disk-") {
			// Strip the "google-" prefix to get the actual GCE disk name
			diskName := strings.TrimPrefix(name, "google-")
			return diskName, nil
		}
	}

	// If no cache disk is found in the local devices, return os.ErrNotExist
	return "", os.ErrNotExist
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
	logging.Infof(ctx, "Disk %s attached to instance %s at %s.", diskName, vmDetails.InstanceName, diskPath)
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

func createSnapshotBuilderLabel(builderName string) string {
	return createHash(builderName)
}

func createSnapshotName(instanceName, builderName string) string {
	prefix := "public"
	if strings.Contains(instanceName, "internal") {
		prefix = "internal"
	}
	return prefix + "-" + createHash(builderName+strconv.FormatInt(time.Now().Unix(), 10))
}

func createHash(input string) string {
	// 1. Compute SHA-256 (32 bytes)
	hash := sha256.Sum256([]byte(input))

	// 2. Create an encoder without padding
	// base32.StdEncoding uses A-Z and 2-7
	// WithPadding(base32.NoPadding) returns a new Encoding object
	encoder := base32.StdEncoding.WithPadding(base32.NoPadding)

	// 3. Encode the hash
	base32Hash := encoder.EncodeToString(hash[:])

	// 4. Convert the encoded string to lowercase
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

func unmountCache(ctx context.Context) error {
	cmd := exec.Command("sudo", "/usr/local/cipd/shared_cache/linux-amd64/mount_disk", "--unmount", "--logtostderr")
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

// createSnapshotFromDisk captures a disk's state into a zonal Instant Snapshot.
func createSnapshotFromDisk(ctx context.Context, vmDetails VMDetails, diskName, builderName string) error {
	instantSnapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewInstantSnapshotsRESTClient: %w", err)
	}
	defer instantSnapshotsClient.Close()

	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	disk, err := disksClient.Get(ctx, &computepb.GetDiskRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Disk:    diskName,
	})
	if err != nil {
		return fmt.Errorf("get disk %s: %w", diskName, err)
	}
	baseCheckoutTime := disk.GetLabels()["base_checkout_time"]
	if baseCheckoutTime == "" {
		baseCheckoutTime = strconv.FormatInt(time.Now().Unix(), 10)
	}

	snapshotName := createSnapshotName(vmDetails.InstanceName, builderName)
	snapshotDesc := fmt.Sprintf("shared GCE cache instant snapshot for builder %s", builderName)
	sourceDiskURI := fmt.Sprintf("projects/%s/zones/%s/disks/%s", vmDetails.ProjectID, vmDetails.Zone, diskName)
	req := &computepb.InsertInstantSnapshotRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		InstantSnapshotResource: &computepb.InstantSnapshot{
			Name:        &snapshotName,
			Description: &snapshotDesc,
			SourceDisk:  &sourceDiskURI,
			Labels: map[string]string{
				"builder":            createSnapshotBuilderLabel(builderName),
				"base_checkout_time": baseCheckoutTime,
			},
		},
	}
	logging.Infof(ctx, "Creating instant snapshot %s from disk %s...", snapshotName, diskName)
	op, err := instantSnapshotsClient.Insert(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to create instant snapshot: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for instant snapshot creation: %w", err)
	}
	logging.Infof(ctx, "Instant Snapshot %s successfully created", snapshotName)
	return nil
}

// createDiskFromSnapshot provisions a new zonal disk prepopulated with data from an Instant Snapshot.
func createDiskFromSnapshot(ctx context.Context, vmDetails VMDetails, diskName, snapshotName, baseCheckoutTime string) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	config, err := getDiskConfig(vmDetails)
	if err != nil {
		return fmt.Errorf("get disk config: %w", err)
	}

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

// getLatestInstantSnapshot fetches the newest instant snapshot for the given builder.
func getLatestInstantSnapshot(ctx context.Context, vmDetails VMDetails, builderName string) (string, string, error) {
	client, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return "", "", fmt.Errorf("NewInstantSnapshotsRESTClient: %w", err)
	}
	defer client.Close()
	// 1. Filter by the label we attached when we created it
	filter := fmt.Sprintf("labels.builder=\"%s\"", createSnapshotBuilderLabel(builderName))

	req := &computepb.ListInstantSnapshotsRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Filter:  &filter,
	}
	it := client.List(ctx, req)

	var latestName string
	var latestTime time.Time
	var latestBaseTime string

	for {
		resp, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return "", "", fmt.Errorf("unable to list instant snapshots: %w", err)
		}

		// InstantSnapshots.CreationTimestamp is a RFC3339 string
		parsedTime, err := time.Parse(time.RFC3339, resp.GetCreationTimestamp())
		if err != nil {
			return "", "", fmt.Errorf("unable to parse instant snapshot creation time, forcing clean build: %w", err)
		}
		if parsedTime.After(latestTime) {
			latestTime = parsedTime
			latestName = resp.GetName()
			latestBaseTime = resp.GetLabels()["base_checkout_time"]
		}
	}

	if latestName == "" {
		return "", "", fmt.Errorf("no instant snapshots found for builder %s", builderName)
	}

	if latestBaseTime != "" {
		timeInt, err := strconv.ParseInt(latestBaseTime, 10, 64)
		if err != nil {
			return "", "", fmt.Errorf("latest snapshot %s has malformed base_checkout_time, forcing clean build", latestName)
		}
		if time.Since(time.Unix(timeInt, 0)) > 24*time.Hour {
			return "", "", fmt.Errorf("latest snapshot %s has base_checkout_time older than 24 hours, forcing clean build", latestName)
		}
	} else {
		return "", "", fmt.Errorf("latest snapshot %s is missing base_checkout_time, forcing clean build", latestName)
	}

	return latestName, latestBaseTime, nil
}

// sortSnapshots sorts slice of InstantSnapshot by CreationTimestamp descending.
func sortSnapshots(snaps []*computepb.InstantSnapshot) {
	slices.SortFunc(snaps, func(a, b *computepb.InstantSnapshot) int {
		// Reverse the arguments for descending order.
		return compareTimestamps(b.GetCreationTimestamp(), a.GetCreationTimestamp())
	})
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

// cleanupProject cleans up old cache entries for a project, dispatching to zonal or aggregated cleanup.
// It initializes a single API client and reuses it across all operations.
func cleanupProject(ctx context.Context, project string, targetZones []string, builderFilter string) error {
	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	// If we have specific zones, we can loop over them and use zonal List (faster, less permissions).
	// If we have no zones, we must use AggregatedList.
	if len(targetZones) > 0 {
		for _, zone := range targetZones {
			if err := cleanupZone(ctx, snapshotsClient, project, zone, builderFilter); err != nil {
				logging.Errorf(ctx, "Failed to cleanup zone %s: %v", zone, err)
			}
		}
		return nil
	}

	return cleanupProjectAggregated(ctx, snapshotsClient, project, builderFilter)
}

// cleanupZone cleans up old cache entries in a specific zone using the provided client.
func cleanupZone(ctx context.Context, snapshotsClient *compute.InstantSnapshotsClient, project, zone string, builderFilter string) error {
	filter := "labels.builder:*"
	if builderFilter != "" {
		filter = fmt.Sprintf("labels.builder = \"%s\"", createSnapshotBuilderLabel(builderFilter))
	}

	req := &computepb.ListInstantSnapshotsRequest{
		Project: project,
		Zone:    zone,
		Filter:  &filter,
	}

	it := snapshotsClient.List(ctx, req)
	var snapshots []*computepb.InstantSnapshot
	for {
		resp, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to list instant snapshots: %w", err)
		}
		snapshots = append(snapshots, resp)
	}

	return cleanupZoneSnapshots(ctx, project, zone, snapshots, builderFilter)
}

// cleanupProjectAggregated cleans up old cache entries across all zones in a project using the provided client.
func cleanupProjectAggregated(ctx context.Context, snapshotsClient *compute.InstantSnapshotsClient, project string, builderFilter string) error {
	filter := "labels.builder:*"
	if builderFilter != "" {
		filter = fmt.Sprintf("labels.builder = \"%s\"", createSnapshotBuilderLabel(builderFilter))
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
		if err := cleanupZoneSnapshots(ctx, project, zoneName, snapshots, builderFilter); err != nil {
			logging.Errorf(ctx, "Failed to cleanup zone %s: %v", zoneName, err)
		}
	}

	return nil
}

func cleanupZoneSnapshots(ctx context.Context, project, zone string, snapshots []*computepb.InstantSnapshot, builderFilter string) error {
	vmDetails := VMDetails{
		ProjectID: project,
		Zone:      zone,
	}

	// Group snapshots by builder, validating timestamps
	snapshotsByBuilder := make(map[string][]*computepb.InstantSnapshot)
	var expectedBuilderLabel string
	if builderFilter != "" {
		expectedBuilderLabel = createSnapshotBuilderLabel(builderFilter)
	}
	for _, resp := range snapshots {
		builder := resp.GetLabels()["builder"]
		if builder != "" {
			if builderFilter != "" && builder != expectedBuilderLabel {
				continue
			}
			// Validate timestamp
			_, err := time.Parse(time.RFC3339, resp.GetCreationTimestamp())
			if err != nil {
				logging.Errorf(ctx, "Zone %s: Failed to parse creation timestamp %q for snapshot %s: %v. Skipping this snapshot.",
					zone, resp.GetCreationTimestamp(), resp.GetName(), err)
				continue
			}
			snapshotsByBuilder[builder] = append(snapshotsByBuilder[builder], resp)
		}
	}

	// Identify old snapshots and their source disks
	var disksToDelete []string
	for builder, snaps := range snapshotsByBuilder {
		if len(snaps) <= 1 {
			continue
		}

		// Sort snapshots by creation timestamp descending.
		sortSnapshots(snaps)

		logging.Infof(ctx, "Zone %s: Builder %s has %d snapshots. Keeping latest: %s (%s)",
			zone, builder, len(snaps), snaps[0].GetName(), snaps[0].GetCreationTimestamp())

		// Older snapshots are from index 1 onwards.
		for _, oldSnap := range snaps[1:] {
			sourceDiskURI := oldSnap.GetSourceDisk()
			if sourceDiskURI == "" {
				logging.Warningf(ctx, "Snapshot %s has no source disk", oldSnap.GetName())
				continue
			}
			diskName := extractDiskName(sourceDiskURI)
			if diskName != "" {
				logging.Infof(ctx, "Marking source disk %s (from snapshot %s, created %s) for deletion",
					diskName, oldSnap.GetName(), oldSnap.GetCreationTimestamp())
				disksToDelete = append(disksToDelete, diskName)
			}
		}
	}

	if len(disksToDelete) == 0 {
		logging.Infof(ctx, "No old cache entries to delete in zone %s.", zone)
		return nil
	}

	// Delete the source disks of old snapshots
	for _, diskName := range disksToDelete {
		logging.Infof(ctx, "Deleting disk %s in zone %s...", diskName, zone)
		if err := deleteDisk(ctx, vmDetails, diskName); err != nil {
			logging.Errorf(ctx, "Failed to delete disk %s: %v", diskName, err)
		} else {
			logging.Infof(ctx, "Successfully deleted disk %s", diskName)
		}
	}

	return nil
}

// getLatestSnapshotZone searches for the newest instant snapshot for the given
// builderName across the specified zones. If targetZones is empty, it searches all zones.
// Returns the zone of the newest snapshot based on a clean build that is less than 24 hours old,
// otherwise returns an empty string.
func getLatestSnapshotZone(ctx context.Context, project string, targetZones []string, builderName string) (string, error) {
	snapshotsClient, err := compute.NewInstantSnapshotsRESTClient(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to create instant snapshots client: %w", err)
	}
	defer snapshotsClient.Close()

	filter := fmt.Sprintf("labels.builder = \"%s\"", createSnapshotBuilderLabel(builderName))

	var latestZone string
	var latestTime time.Time

	checkSnapshot := func(snap *computepb.InstantSnapshot, zoneName string) {
		baseCheckoutTime := snap.GetLabels()["base_checkout_time"]
		if baseCheckoutTime == "" {
			logging.Warningf(ctx, "Snapshot %s in zone %s missing base_checkout_time label, skipping", snap.GetName(), zoneName)
			return
		}
		timeInt, err := strconv.ParseInt(baseCheckoutTime, 10, 64)
		if err != nil {
			logging.Warningf(ctx, "Snapshot %s in zone %s has invalid base_checkout_time %q, skipping", snap.GetName(), zoneName, baseCheckoutTime)
			return
		}
		if time.Since(time.Unix(timeInt, 0)) > 24*time.Hour {
			logging.Infof(ctx, "Snapshot %s in zone %s base_checkout_time is older than 24 hours, skipping", snap.GetName(), zoneName)
			return
		}

		parsedTime, err := time.Parse(time.RFC3339, snap.GetCreationTimestamp())
		if err != nil {
			logging.Warningf(ctx, "Snapshot %s in zone %s has invalid creation timestamp %q, skipping", snap.GetName(), zoneName, snap.GetCreationTimestamp())
			return
		}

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
