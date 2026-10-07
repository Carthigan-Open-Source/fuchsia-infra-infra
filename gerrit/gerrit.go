// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package gerrit

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"go.chromium.org/luci/common/api/gerrit"
	"go.chromium.org/luci/common/errors"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/retry/transient"
	"google.golang.org/grpc/codes"

	"go.fuchsia.dev/infra/rpcutil"
)

const commitQueueLabel = "Commit-Queue"

// Possible messages that CV posts to CLs that pass/fail a dry run.
var passedDryRunMessages = []string{
	"Dry run: This CL passed the CQ dry run.",
	"This CL has passed the run",
}
var failedDryRunMessages = []string{
	"Dry run: Failed builds",
	"This CL has failed the run",
}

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

// Client provides utilities for interacting with a Gerrit project.
type Client struct {
	client  gerritpb.GerritClient
	host    string
	project string
}

// NewClient returns a gerritClientWrapper for a host and project.
func NewClient(host, project string, httpClient *http.Client) (*Client, error) {
	client, err := gerrit.NewRESTClient(httpClient, host, true)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize gerrit client: %w", err)
	}
	return &Client{client: client, host: host, project: project}, nil
}

// GetChange gets info for a Gerrit change.
func (c *Client) GetChange(ctx context.Context, changeNum int64, opts ...gerritpb.QueryOption) (*gerritpb.ChangeInfo, error) {
	var resp *gerritpb.ChangeInfo
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = c.client.GetChange(ctx, &gerritpb.GetChangeRequest{
			Number:  changeNum,
			Options: opts,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		changeURL := fmt.Sprintf("https://%s/c/%s/+/%d", c.host, c.project, changeNum)
		if status, ok := rpcutil.StatusFromError(err); ok && status.Code() == codes.NotFound {
			return nil, fmt.Errorf("change does not exist, or cannot be accessed: %s", changeURL)
		}
		return nil, fmt.Errorf("failed to get change %s: %w", changeURL, err)
	}
	return resp, nil
}

// GetRelatedChanges returns the changes in the relation chain (ancestors and
// descendants) of the given revision of a Gerrit change.
func (c *Client) GetRelatedChanges(ctx context.Context, changeNum int64, revisionID string) (*gerritpb.GetRelatedChangesResponse, error) {
	var resp *gerritpb.GetRelatedChangesResponse
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = c.client.GetRelatedChanges(ctx, &gerritpb.GetRelatedChangesRequest{
			Number:     changeNum,
			Project:    c.project,
			RevisionId: revisionID,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		changeURL := fmt.Sprintf("https://%s/c/%s/+/%d", c.host, c.project, changeNum)
		return nil, fmt.Errorf("failed to get related changes for %s: %w", changeURL, err)
	}
	return resp, nil
}

// CreateChange creates an empty Gerrit change.
func (c *Client) CreateChange(ctx context.Context, subject, baseCommit, ref string) (*gerritpb.ChangeInfo, error) {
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
func (c *Client) EditFile(ctx context.Context, changeNum int64, filepath, content string) error {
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
func (c *Client) PublishEdits(ctx context.Context, changeNum int64) error {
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

// SetLabels sets labels on a Gerrit change.
func (c *Client) SetLabels(ctx context.Context, changeNum int64, dryRun bool, labels map[string]int32) error {
	changeResp, err := c.GetChange(ctx, changeNum, gerritpb.QueryOption_CURRENT_REVISION)
	if err != nil {
		return err
	}
	var reviewResp *gerritpb.ReviewResult
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		reviewResp, err = c.client.SetReview(ctx, &gerritpb.SetReviewRequest{
			Number:     changeNum,
			Project:    c.project,
			RevisionId: changeResp.CurrentRevision,
			Labels:     labels,
		})
		return err
	}, extraTransientRPCCodes...); err != nil {
		return fmt.Errorf("failed to set CQ label: %w", err)
	}

	for key, value := range labels {
		setValue, ok := reviewResp.Labels[key]
		if !ok {
			return fmt.Errorf("%s label was rejected", key)
		}
		if setValue != labels[commitQueueLabel] {
			return fmt.Errorf("%s label is %d; expected %d", key, value, labels[key])
		}

	}
	return nil
}

// CheckPresubmitCompletion checks if a Gerrit change's CQ label is unset or if the
// given Gerrit label is set to a value.
func (c *Client) CheckPresubmitCompletion(ctx context.Context, changeNum int64, verifiedGerritLabel string) error {
	changeInfo, err := c.GetChange(ctx, changeNum, gerritpb.QueryOption_LABELS)
	if err != nil {
		return fmt.Errorf("failed to get change: %w", err)
	}
	if verifiedGerritLabel != "" {
		labelInfo, ok := changeInfo.Labels[verifiedGerritLabel]
		if !ok {
			return fmt.Errorf("%s label was not returned", verifiedGerritLabel)
		}
		if labelInfo.Recommended != nil || labelInfo.Approved != nil || labelInfo.Rejected != nil || labelInfo.Disliked != nil {
			return nil
		}
		return errors.New(fmt.Sprintf("%s label was not initialized with a value", verifiedGerritLabel), transient.Tag)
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

// PresubmitPassed returns true iff a Gerrit change's dry run was successful.
// Assumes that CQ has already finished.
func (c *Client) PresubmitPassed(ctx context.Context, changeNum int64, gerritLabel string) (bool, error) {
	changeInfo, err := c.GetChange(ctx, changeNum, gerritpb.QueryOption_MESSAGES, gerritpb.QueryOption_LABELS)
	if err != nil {
		return false, fmt.Errorf("failed to get change: %w", err)
	}
	if gerritLabel != "" {
		labels := changeInfo.GetLabels()
		labelInfo := labels[gerritLabel]
		areBuildersSuccessful := labelInfo != nil && (labelInfo.Recommended != nil || labelInfo.Approved != nil)
		return areBuildersSuccessful, nil
	}
	// If gerritLabel is unset, unfortunately the only way to determine whether the dry run has passed or
	// failed is to check whether CQ's most recent dry run message has a
	// specific string.
	m := changeInfo.Messages[len(changeInfo.Messages)-1].Message
	// TODO(atyfto): Ignore messages which were not set by CQ. This requires the
	// "tag" field to be included in
	// https://pkg.go.dev/go.chromium.org/luci/common/proto/gerrit#ChangeMessageInfo.
	for _, passedMsg := range passedDryRunMessages {
		if strings.Contains(m, passedMsg) {
			return true, nil
		}
	}
	for _, failedMsg := range failedDryRunMessages {
		if strings.Contains(m, failedMsg) {
			return false, nil
		}
	}
	// If we're here, the most recent message is either not a message set by CQ,
	// or CQ has not set the pass/fail message yet. In the latter case, this may
	// be a transient state where CQ has finished but CQ has not yet posted the
	// message.
	return false, errors.New(fmt.Sprintf("CQ has not set the pass/fail comment"), transient.Tag)
}

// AbandonChange abandons a Gerrit change.
//
// It succeeds if the change is already abandoned.
func (c *Client) AbandonChange(ctx context.Context, changeNum int64) error {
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
