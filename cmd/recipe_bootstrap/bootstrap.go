// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"os"

	"go.chromium.org/luci/cipd/client/cipd"
	"go.chromium.org/luci/luciexe/exe"
	"go.chromium.org/luci/luciexe/invoke"
	"go.fuchsia.dev/infra/cmd/build_init/checkout"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

// BootstrapRecipe implements exe.MainFn, a callback to exe.Run.
// Resolves the recipes version to use given the build input,
// downloads the recipes bundle from CIPD, and uses the bundle to
// run the build.
func bootstrapRecipe(ctx context.Context, build *buildbucketpb.Build, send exe.BuildSender) error {
	// Resolve the recipes version.
	// TODO (fxb/40139): Wrap this code as build.Steps.
	integrationURL, err := resolveIntegrationURL(build.Input)
	if err != nil {
		return err
	}
	if err := checkout.Checkout(*build.Input, *integrationURL, defaultIntegrationRef); err != nil {
		return err
	}
	manifestXML, err := os.Open(recipesManifest)
	if err != nil {
		return err
	}
	defer manifestXML.Close()
	pkg, err := resolveRecipesPackage(manifestXML)
	if err != nil {
		return err
	}

	opts := cipd.ClientOptions{
		ServiceURL: cipdHost,
		Root:       cipdInstallRoot,
	}
	client, err := cipd.NewClient(opts)
	if err != nil {
		return err
	}
	// Ensure recipes bundle at the resolved version and invoke the recipe.
	recipesBundleExePath, err := ensureRecipesBundle(ctx, client, pkg.Version)
	if err != nil {
		return err
	}
	invokeOpts := invoke.Options{
		Namespace: namespace,
	}
	subprocess, err := invoke.Start(ctx, recipesBundleExePath, build, &invokeOpts)
	if err != nil {
		return err
	}

	// Add recipe execution steps to the build.
	build.Steps = append(build.Steps, subprocess.Step)
	send()

	_, err = subprocess.Wait()
	return err
}
