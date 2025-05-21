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

	return client.LogBetween(ctx, oldRev, newRev)
}

type gerritClient interface {
	SearchChanges(ctx context.Context, host string, query string) ([]*gerritpb.ChangeInfo, error)
}

type realGerritClient struct {
	authClient *http.Client
}

func (g *realGerritClient) SearchChanges(ctx context.Context, host string, query string) ([]*gerritpb.ChangeInfo, error) {
	client, err := gerrit.NewRESTClient(g.authClient, host, true)
	if err != nil {
		return nil, fmt.Errorf("failed to create gerrit client for %s: %w", host, err)
	}

	req := &gerritpb.ListChangesRequest{
		Query: query,
		Options: []gerritpb.QueryOption{
			gerritpb.QueryOption_CURRENT_REVISION,
			gerritpb.QueryOption_CURRENT_COMMIT,
		},
	}

	var resp *gerritpb.ListChangesResponse
	if err := rpcutil.RequestWithRetries(ctx, func() error {
		var err error
		resp, err = client.ListChanges(ctx, req)
		return err
	}); err != nil {
		return nil, err
	}
	return resp.GetChanges(), nil
}
