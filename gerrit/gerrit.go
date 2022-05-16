// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package gerrit

import (
	"context"
	"fmt"
	"net/http"

	"go.chromium.org/luci/common/api/gerrit"
	"go.chromium.org/luci/common/errors"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/retry/transient"
	"google.golang.org/grpc/codes"

	"go.fuchsia.dev/infra/rpcutil"
)

const commitQueueLabel = "Commit-Queue"

// Extra RPC codes for which we should retry requests. These aren't always
// transient so they may result in some spurious retries, but the cost of
// unnecessary retries is worth it to avoid the occasional infra failure.
var extraTransientRPCCodes = []codes.Code{
	// May occur when a backend race condition results in a new change not yet
	// being visible.
	codes.NotFound,
	// May also occur due to backend race conditions.
	codes.AlreadyExists,
}

// gerritClientWrapper provides utilities for interacting with a Gerrit project.
type gerritClientWrapper struct {
	client  gerritpb.GerritClient
	project string
}

// NewClient returns a gerritClientWrapper for a host and project.
func NewClient(host, project string, httpClient *http.Client) (*gerritClientWrapper, error) {
	client, err := gerrit.NewRESTClient(httpClient, host, true)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize gerrit client: %w", err)
	}
	return &gerritClientWrapper{client: client, project: project}, nil
}

// GetChange gets info for a Gerrit change.
func (c *gerritClientWrapper) GetChange(ctx context.Context, changeNum int64, opts ...gerritpb.QueryOption) (*gerritpb.ChangeInfo, error) {
	var resp *gerritpb.ChangeInfo
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = c.client.GetChange(ctx, &gerritpb.GetChangeRequest{
			Number:  changeNum,
			Options: opts,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return nil, fmt.Errorf("failed to get change: %w", err)
	}
	return resp, nil
}

// CreateChange creates an empty Gerrit change.
func (c *gerritClientWrapper) CreateChange(ctx context.Context, subject, baseCommit, ref string) (*gerritpb.ChangeInfo, error) {
	var resp *gerritpb.ChangeInfo
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = c.client.CreateChange(ctx, &gerritpb.CreateChangeRequest{
			Project:    c.project,
			Ref:        ref,
			Subject:    subject,
			BaseCommit: baseCommit,
			Notify:     gerritpb.Notify_NOTIFY_NONE,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return nil, fmt.Errorf("failed to create change: %w", err)
	}
	return resp, nil
}

// EditFile edits a single file for a Gerrit change.
func (c *gerritClientWrapper) EditFile(ctx context.Context, changeNum int64, filepath, content string) error {
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		_, err := c.client.ChangeEditFileContent(ctx, &gerritpb.ChangeEditFileContentRequest{
			Number:   changeNum,
			Project:  c.project,
			FilePath: filepath,
			Content:  []byte(content),
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return fmt.Errorf("failed to edit %s: %w", filepath, err)
	}
	return nil
}

// PublishEdits publishes all pending edits on a Gerrit change.
func (c *gerritClientWrapper) PublishEdits(ctx context.Context, changeNum int64) error {
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		_, err := c.client.ChangeEditPublish(ctx, &gerritpb.ChangeEditPublishRequest{
			Number:  changeNum,
			Project: c.project,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return fmt.Errorf("failed to publish edits: %w", err)
	}
	return nil
}

// SetCQLabel sets the CQ+1/2 label on a Gerrit change.
func (c *gerritClientWrapper) SetCQLabel(ctx context.Context, changeNum int64, dryRun bool) error {
	cqValue := int32(2)
	if dryRun {
		cqValue = int32(1)
	}
	changeResp, err := c.GetChange(ctx, changeNum, gerritpb.QueryOption_CURRENT_REVISION)
	if err != nil {
		return err
	}
	var reviewResp *gerritpb.ReviewResult
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		reviewResp, err = c.client.SetReview(ctx, &gerritpb.SetReviewRequest{
			Number:     changeNum,
			Project:    c.project,
			RevisionId: changeResp.CurrentRevision,
			Labels:     map[string]int32{commitQueueLabel: cqValue},
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return fmt.Errorf("failed to set CQ label: %w", err)
	}
	setValue, ok := reviewResp.Labels[commitQueueLabel]
	if !ok {
		return fmt.Errorf("%s label was rejected", commitQueueLabel)
	}
	if setValue != cqValue {
		return fmt.Errorf("%s label is %d; expected %d", commitQueueLabel, setValue, cqValue)
	}
	return nil
}

// CheckCQCompletion checks if a Gerrit change's CQ label is unset.
func (c *gerritClientWrapper) CheckCQCompletion(ctx context.Context, changeNum int64) error {
	changeInfo, err := c.GetChange(ctx, changeNum, gerritpb.QueryOption_LABELS)
	if err != nil {
		return fmt.Errorf("failed to get change: %w", err)
	}
	labelInfo, ok := changeInfo.Labels[commitQueueLabel]
	if !ok {
		return fmt.Errorf("%s label was not returned", commitQueueLabel)
	}
	// The CQ label will be unset eventually, so tag this error as transient.
	if labelInfo.Value != 0 {
		return errors.New(fmt.Sprintf("%s label is still set", commitQueueLabel), transient.Tag)
	}
	return nil
}

// AbandonChange abandons a Gerrit change.
//
// It succeeds if the change is already abandoned.
func (c *gerritClientWrapper) AbandonChange(ctx context.Context, changeNum int64) error {
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		_, err := c.client.AbandonChange(ctx, &gerritpb.AbandonChangeRequest{
			Number:  changeNum,
			Project: c.project,
		})
		if status, ok := rpcutil.StatusFromError(err); ok {
			// Gerrit will return an error if the change is already abandoned,
			// but most of the time we want this operation to be idempotent so
			// we should ignore this error.
			if status.Code() == codes.FailedPrecondition &&
				status.Message() == "change is abandoned" {
				return nil
			}
		}
		return err
	}, extraTransientRPCCodes...); err != nil {
		return fmt.Errorf("failed to abandon change: %w", err)
	}
	return nil
}
