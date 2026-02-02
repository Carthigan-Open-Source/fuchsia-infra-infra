// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package gitiles

import (
	"context"
	"fmt"
	"math"
	"net/http"

	"go.chromium.org/luci/common/api/gitiles"
	"go.chromium.org/luci/common/proto/git"
	gitilespb "go.chromium.org/luci/common/proto/gitiles"
	"go.fuchsia.dev/infra/rpcutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// noSuchCommittishError will be returned from a function that gets a NotFound
// response from Gitiles when trying to look up a specific ref or commit.
type noSuchCommittishError struct {
	remote     string
	committish string
}

func (e noSuchCommittishError) Error() string {
	return fmt.Sprintf("%q does not exist in repository %s", e.committish, e.remote)
}

func (e noSuchCommittishError) IsInfraFailure() bool {
	return false
}

// Client provides utilities for interacting with a Gitiles project.
type Client struct {
	client  gitilespb.GitilesClient
	project string
	host    string
}

// NewClient returns a gitilesClientWrapper for a host and project.
func NewClient(host, project string, httpClient *http.Client) (*Client, error) {
	client, err := gitiles.NewRESTClient(httpClient, host, true)
	if err != nil {
		return nil, err
	}
	return &Client{client: client, project: project, host: host}, nil
}

// LatestCommit resolves a ref to a revision.
func (c *Client) LatestCommit(ctx context.Context, ref string) (string, error) {
	log, err := c.Log(ctx, ref, 1)
	if err != nil {
		return "", err
	}
	return log[0].GetId(), nil
}

// Log returns a slice of commits of length `numCommits` starting from `committish`.
func (c *Client) Log(ctx context.Context, committish string, numCommits int) ([]*git.Commit, error) {
	req := &gitilespb.LogRequest{
		Project:    c.project,
		Committish: committish,
	}
	log, err := c.log(ctx, req, numCommits)
	if err != nil {
		return nil, err
	}
	if len(log) == 0 {
		return nil, fmt.Errorf("empty log for %s", c.urlForLogRequest(req))
	}
	return log, nil
}

// Log returns a slice of commits between startCommit and endCommit, excluding
// startCommit itself.
func (c *Client) LogBetween(ctx context.Context, startCommit, endCommit string) ([]*git.Commit, error) {
	req := &gitilespb.LogRequest{
		Project:            c.project,
		Committish:         endCommit,
		ExcludeAncestorsOf: startCommit,
	}
	return c.log(ctx, req, 0)
}

// log sends the gitiles log request. Setting numCommits to zero or a negative
// number fetches all requested commits.
func (c *Client) log(ctx context.Context, req *gitilespb.LogRequest, numCommits int) ([]*git.Commit, error) {
	if numCommits <= 0 {
		numCommits = math.MaxInt32
	}

	var result []*git.Commit

	// Copy to avoid mutating the input.
	if req.PageSize != 0 || req.PageToken != "" {
		return nil, fmt.Errorf("PageSize and PageToken must not be set")
	}
	req = proto.CloneOf(req)
	req.PageSize = 100

	var resp *gitilespb.LogResponse
	for (resp == nil || resp.NextPageToken != "") && len(result) < numCommits {
		if resp != nil {
			req.PageToken = resp.NextPageToken
		}
		// Fetch only as many commits as necessary if we're close to the number
		// required.
		if need := int32(numCommits - len(result)); need < req.PageSize {
			req.PageSize = need
		}

		if err := rpcutil.RequestWithRetries(ctx, func() error {
			var err error
			if resp, err = c.client.Log(ctx, req); err != nil {
				if s, ok := status.FromError(err); ok && s.Code() == codes.NotFound {
					return noSuchCommittishError{
						remote:     fmt.Sprintf("%s/%s", c.host, c.project),
						committish: req.Committish,
					}
				}
				return err
			}
			return nil
			// 404s may result from transient Gerrit backend inconsistencies.
		}, codes.NotFound); err != nil {
			return nil, fmt.Errorf("failed to get log for %s: %w", c.urlForLogRequest(req), err)
		}
		result = append(result, resp.Log...)
	}

	return result, nil
}

func (c *Client) urlForLogRequest(req *gitilespb.LogRequest) string {
	url := fmt.Sprintf("%s/%s/+/", c.host, c.project)
	if req.ExcludeAncestorsOf != "" {
		url += fmt.Sprintf("%s..%s", req.ExcludeAncestorsOf, req.Committish)
	} else {
		url += req.Committish
	}
	return url
}

// DownloadFile returns the contents of the file at `path` and `ref`.
func (c *Client) DownloadFile(ctx context.Context, path, ref string) (string, error) {
	resp, err := c.client.DownloadFile(ctx, &gitilespb.DownloadFileRequest{
		Project:    c.project,
		Committish: ref,
		Path:       path,
	})
	if err != nil {
		return "", fmt.Errorf("failed to download %s: %w", path, err)
	}
	return resp.Contents, nil
}
