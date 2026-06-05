// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"cloud.google.com/go/compute/metadata"
	"go.chromium.org/luci/common/logging"
	"google.golang.org/protobuf/proto"
)

type VMDetails struct {
	ProjectID    string
	Zone         string
	InstanceName string
}

// getVMDetails gets the VM details from the metadata server.
func getVMDetails(ctx context.Context) (*VMDetails, error) {
	if !metadata.OnGCE() {
		return nil, fmt.Errorf("not running on Google Cloud Compute Engine")
	}
	zone, err := metadata.ZoneWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get the zone: %w", err)
	}
	logging.Infof(ctx, "Zone is: %s.", zone)
	instanceName, err := metadata.InstanceNameWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get the instance name: %w", err)
	}
	logging.Infof(ctx, "Instance name is: %s.", instanceName)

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
		ProjectID:    projectID,
		Zone:         zone,
		InstanceName: instanceName,
	}, nil
}

// getRealProjectID bypasses the LUCI local proxy and asks the actual GCE
// metadata server for the GCP Project ID.
func getRealProjectID(ctx context.Context) (string, error) {
	// URL of the GCP metadata server (bypassing GCE_METADATA_HOST)
	req, err := http.NewRequestWithContext(ctx, "GET", "http://metadata.google.internal/computeMetadata/v1/project/project-id", nil)
	if err != nil {
		return "", fmt.Errorf("failed to create request: %w", err)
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
		return "", fmt.Errorf("failed to read metadata body: %w", err)
	}

	// Clean up any trailing newlines or whitespace
	projectID := strings.TrimSpace(string(bodyBytes))

	if projectID == "" || projectID == "none" {
		return "", fmt.Errorf("metadata server returned invalid project ID: '%s'", projectID)
	}

	return projectID, nil
}

// getDiskName returns the disk name for the given zone and instance name.
func getDiskName(zone, instanceName string) (string, error) {
	_, after, found := strings.Cut(instanceName, zone+"-")
	if !found {
		return "", fmt.Errorf("zone %s not found in instance name %s", zone, instanceName)
	}
	return fmt.Sprintf("temp-disk-%s", after), nil
}

// createBlankDisk creates a blank zonal disk with the given disk name.
func createBlankDisk(ctx context.Context, vmDetails VMDetails, sizeGb int64, diskName string) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	// Define a blank disk (no sourceImage or sourceSnapshot)
	disk := &computepb.Disk{
		Name:   proto.String(diskName),
		Zone:   proto.String(vmDetails.Zone),
		Type:   proto.String(fmt.Sprintf("zones/%s/diskTypes/pd-balanced", vmDetails.Zone)),
		SizeGb: proto.Int64(sizeGb),
	}
	req := &computepb.InsertDiskRequest{
		Project:      vmDetails.ProjectID,
		Zone:         vmDetails.Zone,
		DiskResource: disk,
	}

	op, err := disksClient.Insert(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to create a blank disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for the operation: %w", err)
	}

	logging.Infof(ctx, "Blank disk %s created. Ready for file copy.", diskName)
	return nil
}

// attachDisk attaches a disk to the VM and waits for the device to be available.
func attachDisk(ctx context.Context, vmDetails VMDetails, diskName string) error {
	if err := attachDiskToInstance(ctx, vmDetails, diskName); err != nil {
		return fmt.Errorf("failed to attach a disk: %w", err)
	}
	diskPath := fmt.Sprintf("/dev/disk/by-id/google-%s", diskName)
	if err := waitForDevice(ctx, diskPath, 5*time.Minute); err != nil {
		return fmt.Errorf("failed to wait for disk device to be attached to the VM: %w", err)
	}
	logging.Infof(ctx, "Disk %s attached to instance %s at %s.", diskName, vmDetails.InstanceName, diskPath)
	return nil
}

// attachDiskToInstance attaches an existing zonal disk to a running VM instance.
func attachDiskToInstance(ctx context.Context, vmDetails VMDetails, diskName string) error {
	instancesClient, err := compute.NewInstancesRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewInstancesRESTClient: %w", err)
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
		return fmt.Errorf("NewInstancesRESTClient: %w", err)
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
		return fmt.Errorf("failed to detach disk: %w", err)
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
		return fmt.Errorf("NewDisksRESTClient: %w", err)
	}
	defer disksClient.Close()

	deleteReq := &computepb.DeleteDiskRequest{
		Project: vmDetails.ProjectID,
		Zone:    vmDetails.Zone,
		Disk:    diskName,
	}

	deleteOp, err := disksClient.Delete(ctx, deleteReq)
	if err != nil {
		return fmt.Errorf("failed to delete disk: %w", err)
	}
	if err = deleteOp.Wait(ctx); err != nil {
		return fmt.Errorf("delete operation failed: %w", err)
	}

	logging.Infof(ctx, "Disk %s deleted successfully.", diskName)
	return nil
}

func runMountCacheBinary(ctx context.Context) error {
	cmd := exec.Command("sudo", "/usr/local/cipd/shared_cache/linux-amd64/mount_disk", "--mount", "--logtostderr")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to run shared_cache binary successfully: %w\n%s", err, out)
	}
	logging.Infof(ctx, "Output of %s command: %s.", cmd.String(), strings.ReplaceAll(string(out), "\n", " "))
	return nil
}

func runUnmountBinary(ctx context.Context) error {
	cmd := exec.Command("sudo", "/usr/local/cipd/shared_cache/linux-amd64/mount_disk", "--unmount", "--logtostderr")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("failed to unmount disk: %w\n%s", err, out)
	}
	logging.Infof(ctx, "Output of %s command: %s.", cmd.String(), strings.ReplaceAll(string(out), "\n", " "))
	return nil
}
