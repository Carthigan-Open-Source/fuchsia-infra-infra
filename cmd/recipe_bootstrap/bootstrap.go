// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"os"
	"path/filepath"

	"go.chromium.org/luci/luciexe/exe"
	"go.chromium.org/luci/luciexe/invoke"
	"go.fuchsia.dev/infra/cmd/build_init/checkout"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/logdog/client/butlerlib/bootstrap"
)

// A stepFunc which resolves an integration checkout.
func resolveCheckout(ctx context.Context, build *buildbucketpb.Build) error {
	integrationURL, err := resolveIntegrationURL(build.Input)
	if err != nil {
		return err
	}
	return checkout.Checkout(*build.Input, *integrationURL, defaultIntegrationRef)
}

// A stepFunc which resolves the recipes version in a checkout and downloads the bundle.
func resolveRecipeBundle(ctx context.Context, build *buildbucketpb.Build) error {
	manifestXML, err := os.Open(recipesManifest)
	if err != nil {
		return err
	}
	defer manifestXML.Close()
	pkg, err := resolveRecipesPackage(manifestXML)
	if err != nil {
		return err
	}
	return ensure(ctx, pkg, cipdRoot)
}

// BootstrapRecipe implements exe.MainFn, a callback to exe.Run.
// Resolves the recipes version to use given the build input,
// downloads the recipe bundle from CIPD, and uses the bundle to
// run the build.
func bootstrapRecipe(ctx context.Context, build *buildbucketpb.Build, send exe.BuildSender) error {
	// Get LogDog bootstrap to enable streaming step errors.
	logdogBootstrap, err := bootstrap.Get()
	if err != nil {
		return err
	}
	sr := stepRunner{
		build:     build,
		send:      send,
		bootstrap: logdogBootstrap,
	}
	// Resolve integration checkout in a step.
	if err := sr.runStep(ctx, "resolve checkout", resolveCheckout); err != nil {
		return err
	}
	// Resolve recipe bundle in a step.
	if err := sr.runStep(ctx, "resolve recipe bundle", resolveRecipeBundle); err != nil {
		return err
	}

	// Invoke the recipe.
	invokeOpts := invoke.Options{Namespace: namespace}
	subprocess, err := invoke.Start(ctx, filepath.Join(cipdRoot, "luciexe"), build, &invokeOpts)
	if err != nil {
		return err
	}

	// Add recipe execution steps to the build.
	build.Steps = append(build.Steps, subprocess.Step)
	send()
	_, err = subprocess.Wait()
	return err
}
