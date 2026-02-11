// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"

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

func getVMDetails(ctx context.Context) (*VMDetails, error) {
	if !metadata.OnGCE() {
		return nil, fmt.Errorf("not running on Google Cloud Compute Engine")
	}
	projectID := "fuchsia-infra"
	logging.Infof(ctx, "project id is: %s", projectID)
	zone, err := metadata.ZoneWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get the zone: %w", err)
	}
	logging.Infof(ctx, "zone is: %s", zone)
	instanceName, err := metadata.InstanceNameWithContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get the instance name: %w", err)
	}
	logging.Infof(ctx, "instance name is: %s", instanceName)
	return &VMDetails{
		ProjectID:    projectID,
		Zone:         zone,
		InstanceName: instanceName,
	}, nil
}

// createBlankDisk creates a blank zonal disk with the given disk name.
func createBlankDisk(ctx context.Context, projectID, zone, diskName string, sizeGb int64) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksClient: %w", err)
	}
	defer disksClient.Close()

	// Define a blank disk (no sourceImage or sourceSnapshot)
	disk := &computepb.Disk{
		Name:   proto.String(diskName),
		Zone:   proto.String(zone),
		Type:   proto.String(fmt.Sprintf("zones/%s/diskTypes/pd-balanced", zone)),
		SizeGb: proto.Int64(sizeGb),
	}
	req := &computepb.InsertDiskRequest{
		Project:      projectID,
		Zone:         zone,
		DiskResource: disk,
	}

	op, err := disksClient.Insert(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to create a blank disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for the operation: %w", err)
	}

	logging.Infof(ctx, "Blank disk %s created. Ready for file copy.\n", diskName)
	return nil
}

// attachDisk attaches an existing zonal disk to a running VM instance.
func attachDisk(ctx context.Context, projectID, zone, instanceName, diskName string) error {
	instancesClient, err := compute.NewInstancesRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewInstancesClient: %w", err)
	}
	defer instancesClient.Close()

	// Construct the full URI for the disk source
	// Format: projects/{project}/zones/{zone}/disks/{diskName}
	diskSourceURI := fmt.Sprintf("projects/%s/zones/%s/disks/%s", projectID, zone, diskName)
	// Define an attached disk
	attachedDisk := &computepb.AttachedDisk{
		Source:     proto.String(diskSourceURI),
		DeviceName: proto.String(diskName), // Name seen inside the OS (ex: /dev/disk/by-id/google-my-disk)
		Mode:       proto.String(computepb.AttachedDisk_READ_WRITE.String()),
		Type:       proto.String(computepb.AttachedDisk_PERSISTENT.String()),
	}
	req := &computepb.AttachDiskInstanceRequest{
		Project:              projectID,
		Zone:                 zone,
		Instance:             instanceName,
		AttachedDiskResource: attachedDisk,
	}

	op, err := instancesClient.AttachDisk(ctx, req)
	if err != nil {
		return fmt.Errorf("unable to attach disk: %w", err)
	}
	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("unable to wait for the operation: %w", err)
	}

	logging.Infof(ctx, "Disk %s attached to instance %s successfully\n", diskName, instanceName)
	return nil
}

// detachDisk detaches a zonal disk from a running VM instance.
func detachDisk(ctx context.Context, projectID, zone, instanceName, diskName string) error {
	instancesClient, err := compute.NewInstancesRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewInstancesClient: %w", err)
	}
	defer instancesClient.Close()

	logging.Infof(ctx, "Detaching disk %s from instance %s...\n", diskName, instanceName)
	req := &computepb.DetachDiskInstanceRequest{
		Project:    projectID,
		Zone:       zone,
		Instance:   instanceName,
		DeviceName: diskName,
	}

	op, err := instancesClient.DetachDisk(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to delete disk: %w", err)
	}

	if err = op.Wait(ctx); err != nil {
		return fmt.Errorf("delete operation failed: %w", err)
	}

	logging.Infof(ctx, "Disk %s deleted successfully.\n", diskName)
	return nil
}

// deleteDisk deletes a zonal disk.
func deleteDisk(ctx context.Context, projectID, zone, diskName string) error {
	disksClient, err := compute.NewDisksRESTClient(ctx)
	if err != nil {
		return fmt.Errorf("NewDisksClient: %w", err)
	}
	defer disksClient.Close()

	deleteReq := &computepb.DeleteDiskRequest{
		Project: projectID,
		Zone:    zone,
		Disk:    diskName,
	}

	deleteOp, err := disksClient.Delete(ctx, deleteReq)
	if err != nil {
		return fmt.Errorf("failed to delete disk: %w", err)
	}
	if err = deleteOp.Wait(ctx); err != nil {
		return fmt.Errorf("delete operation failed: %w", err)
	}

	logging.Infof(ctx, "Disk %s deleted successfully.\n", diskName)
	return nil
}
