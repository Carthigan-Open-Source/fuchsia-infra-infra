// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"path"

	"go.chromium.org/luci/cipd/client/cipd"
	"go.chromium.org/luci/cipd/common"
)

type minimalClient interface {
	ResolveVersion(ctx context.Context, packageName, version string) (common.Pin, error)
	EnsurePackages(ctx context.Context, pkgs common.PinSliceBySubdir, paranoia cipd.ParanoidMode, maxThreads int, dryRun bool) (cipd.ActionMap, error)
}

type newClientFunc func(opts cipd.ClientOptions) (minimalClient, error)

// Ensure recipes bundle at a specified version from CIPD.
func ensureRecipesBundle(ctx context.Context, client minimalClient, version string) (string, error) {
	installDir := recipePackageName
	pin, err := client.ResolveVersion(ctx, recipePackageName, version)
	if err != nil {
		return "", fmt.Errorf("could not resolve recipes bundle version: %v", err)
	}
	pkgs := common.PinSliceBySubdir{installDir: []common.Pin{pin}}
	_, err = client.EnsurePackages(ctx, pkgs, cipd.CheckPresence, cipdMaxThreads, false)
	if err != nil {
		return "", fmt.Errorf("could not ensure recipe bundle: %v", err)
	}
	return path.Join(cipdInstallRoot, cipdInstallDir), nil
}
