// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"testing"

	"go.chromium.org/luci/cipd/client/cipd"
	"go.chromium.org/luci/cipd/common"
)

// mockClient implements a mock of the minimalClient interface.
type mockClient struct {
	resolveErr error
	ensureErr  error
}

func (c mockClient) ResolveVersion(ctx context.Context, packageName, version string) (common.Pin, error) {
	if c.resolveErr != nil {
		return common.Pin{}, c.resolveErr
	}
	return common.Pin{
		PackageName: recipePackageName,
		InstanceID:  "instance_id",
	}, nil
}

func (c mockClient) EnsurePackages(ctx context.Context, pkgs common.PinSliceBySubdir, paranoia cipd.ParanoidMode, maxThreads int, dryRun bool) (cipd.ActionMap, error) {
	return cipd.ActionMap{}, c.ensureErr
}

func mockNewClient(opts cipd.ClientOptions) (minimalClient, error) {
	return mockClient{
		resolveErr: nil,
		ensureErr:  nil,
	}, nil
}

func mockResolveErrClient(opts cipd.ClientOptions) (minimalClient, error) {
	return mockClient{
		resolveErr: errors.New("cannot resolve version"),
		ensureErr:  nil,
	}, nil
}

func mockEnsureErrClient(opts cipd.ClientOptions) (minimalClient, error) {
	return mockClient{
		resolveErr: nil,
		ensureErr:  errors.New("cannot ensure package"),
	}, nil
}

func TestEnsureRecipesBundle(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		version    string
		clientFunc newClientFunc
		resolveErr bool
		ensureErr  bool
	}{
		{
			"valid",
			mockNewClient,
			false,
			false,
		},
		{
			"unresolvable",
			mockResolveErrClient,
			true,
			false,
		},
		{
			"unensurable",
			mockEnsureErrClient,
			false,
			true,
		},
	}

	for _, test := range tests {
		ctx := context.Background()
		client, err := test.clientFunc(cipd.ClientOptions{})
		_, err = ensureRecipesBundle(ctx, client, test.version)
		if err == nil {
			if test.resolveErr || test.ensureErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.resolveErr && !test.ensureErr {
			t.Fatalf("got unexpected error %v", err)
		}
	}
}
