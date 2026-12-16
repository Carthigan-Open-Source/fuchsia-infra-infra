// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"go.chromium.org/luci/common/api/gerrit"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/proto/git"
	"go.fuchsia.dev/infra/gitiles"
	"go.fuchsia.dev/infra/rpcutil"
	"google.golang.org/grpc"
)

type gitilesClient interface {
	Log(ctx context.Context, remote *url.URL, oldRev, newRev string) ([]*git.Commit, error)
}

type realGitilesClient struct {
	authClient *http.Client
}

func (g *realGitilesClient) Log(ctx context.Context, remote *url.URL, oldRev, newRev string) ([]*git.Commit, error) {
	client, err := gitiles.NewClient(remote.Host, strings.Trim(remote.Path, "/"), g.authClient)
	if err != nil {
		return nil, fmt.Errorf("failed to create gitiles client for %s: %w", remote.Host, err)
	}

	commits, err := client.LogBetween(ctx, oldRev, newRev)
	if err != nil || len(commits) <= 1 {
		return commits, err
	}

	// If there is more than 1 commit in the log, we want to only include the direct
	// chain from the oldRev to the newRev which we can follow by looking at the parents
	// of each commit. Merge commits usually come from another branch so they shouldn't
	// have a parent to child link to the oldRev, so we should be able to exclude them
	// by only looking at the children of the oldRev.
	parentToChild := make(map[string][]string)
	for _, commit := range commits {
		for _, parent := range commit.Parents {
			if _, ok := parentToChild[parent]; !ok {
				parentToChild[parent] = []string{}
			}
			parentToChild[parent] = append(parentToChild[parent], commit.Id)
		}
	}
	currentCommit := oldRev
	revisionsToInclude := map[string]struct{}{currentCommit: {}}
	for currentCommit != newRev {
		children, ok := parentToChild[currentCommit]
		if !ok {
			return nil, fmt.Errorf("%s is not a parent of any other commit in the log", currentCommit)
		}
		if len(children) > 1 {
			return nil, fmt.Errorf("multiple commits (%s) have the same parent %s", children, currentCommit)
		}
		currentCommit = children[0]
		revisionsToInclude[currentCommit] = struct{}{}
	}
	excludingMergeCommits := []*git.Commit{}
	for _, commit := range commits {
		if _, ok := revisionsToInclude[commit.Id]; ok {
			excludingMergeCommits = append(excludingMergeCommits, commit)
		}
	}
	return excludingMergeCommits, err
}

type gerritClient interface {
	SearchChanges(ctx context.Context, host string, query string, opts ...gerritpb.QueryOption) ([]*gerritpb.ChangeInfo, error)
}

type realGerritClient struct {
	authClient *http.Client
}

type retryingListChangesClient struct {
	client gerrit.PagingListChangesClient
}

func (r retryingListChangesClient) ListChanges(ctx context.Context, req *gerritpb.ListChangesRequest, opts ...grpc.CallOption) (*gerritpb.ListChangesResponse, error) {
	var resp *gerritpb.ListChangesResponse
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = r.client.ListChanges(ctx, req, opts...)
		return err
	}); err != nil {
		return nil, err
	}
	return resp, nil
}

func (g *realGerritClient) SearchChanges(ctx context.Context, host string, query string, opts ...gerritpb.QueryOption) ([]*gerritpb.ChangeInfo, error) {
	client, err := gerrit.NewRESTClient(g.authClient, host, true)
	if err != nil {
		return nil, fmt.Errorf("failed to create gerrit client for %s: %w", host, err)
	}
	return searchChangesWithClient(ctx, client, host, query, opts...)
}

func searchChangesWithClient(ctx context.Context, client gerrit.PagingListChangesClient, host, query string, opts ...gerritpb.QueryOption) ([]*gerritpb.ChangeInfo, error) {
	req := &gerritpb.ListChangesRequest{
		Query:   query,
		Options: opts,
	}

	resp, err := gerrit.PagingListChanges(ctx, retryingListChangesClient{client: client}, req, gerrit.PagingListChangesOptions{
		Limit:    1000,
		PageSize: 100,
	})
	if err != nil {
		return nil, err
	}
	if resp.GetMoreChanges() {
		return nil, fmt.Errorf("Gerrit query %q on %s exceeded pagination limit (%d changes); results were truncated", query, host, len(resp.GetChanges()))
	}
	return resp.GetChanges(), nil
}
