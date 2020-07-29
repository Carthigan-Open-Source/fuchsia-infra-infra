// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/ioutil"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/golang/protobuf/proto"
	"go.fuchsia.dev/infra/cmd/build_init/checkout"

	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

const (
	// Root dir to ensure recipe bundle CIPD package.
	cipdRoot = "rb"

	// Default integration ref to fetch, if not passed through build properties.
	defaultIntegrationRef = "HEAD"

	// Recipe manifest filename relative to root of an integration checkout.
	recipesManifest = "infra/recipes"

	// Recipe bundle CIPD package name to use.
	recipesPackageName = "fuchsia/infra/recipe_bundles/fuchsia.googlesource.com/infra/recipes"
)

// resolveRecipeVersion resolves the recipe version to use, ensuring that it
// is set in Build.Input.Properties.
//
// If the recipe version is not already set in Build.Input.Properties, this
// function does a checkout and sets the recipe version property.
func resolveRecipeVersion(ctx context.Context, build *buildbucketpb.Build) error {
	recipeVersion, err := getRecipeVersionProperty(build)
	if err != nil {
		return err
	}
	// If the recipe version property is already set, we're done.
	if recipeVersion != "" {
		return nil
	}
	// Otherwise, resolve the recipe version from the checkout.
	integrationURL, err := resolveIntegrationURL(build.Input)
	if err != nil {
		return err
	}
	// Do a checkout in a temporary directory to avoid checkout conflicts with
	// the recipe's working directory.
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	dir, err := ioutil.TempDir(cwd, "checkout")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := checkout.Checkout(*build.Input, *integrationURL, defaultIntegrationRef, dir); err != nil {
		return fmt.Errorf("failed to checkout: %v", err)
	}
	manifestXML, err := os.Open(filepath.Join(dir, recipesManifest))
	if err != nil {
		return err
	}
	defer manifestXML.Close()
	pkg, err := resolveRecipesPackage(manifestXML)
	if err != nil {
		return err
	}
	return setRecipeVersionProperty(build, pkg.Version)
}

// downloadRecipeBundle downloads the recipe bundle at the version specified by
// Build.Input.Properties.
func downloadRecipeBundle(ctx context.Context, build *buildbucketpb.Build) error {
	recipeVersion, err := getRecipeVersionProperty(build)
	if err != nil {
		return err
	}
	if recipeVersion == "" {
		return errors.New("recipe_version property is unexpectedly empty")
	}
	pkg := packageDef{
		Name:    recipesPackageName,
		Version: recipeVersion,
	}
	return ensure(ctx, &pkg, cipdRoot)
}

// executeRecipe exec's a recipe bundle, passing build.proto through stdin.
func executeRecipe(ctx context.Context, rbPath string, build *buildbucketpb.Build) error {
	cmd := exec.CommandContext(ctx, rbPath)
	inputData, err := proto.Marshal(build)
	if err != nil {
		return fmt.Errorf("could not marshal input build: %v", err)
	}
	cmd.Stdin = bytes.NewBuffer(inputData)
	return cmd.Run()
}

func main() {
	ctx := context.Background()
	ctx = gologger.StdConfig.Use(ctx)
	data, err := ioutil.ReadAll(os.Stdin)
	if err != nil {
		logging.Errorf(ctx, "failed to read build.proto from stdin: %v", err)
	}
	build := &buildbucketpb.Build{}
	if err := proto.Unmarshal(data, build); err != nil {
		logging.Errorf(ctx, "failed to unmarshal build.proto from stdin: %v", err)
	}
	if err := resolveRecipeVersion(ctx, build); err != nil {
		logging.Errorf(ctx, "failed to resolve recipe version: %v", err)
	}
	if err := downloadRecipeBundle(ctx, build); err != nil {
		logging.Errorf(ctx, "failed to download recipe bundle: %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		logging.Errorf(ctx, "failed to get working directory: %v", err)
	}
	os.Stderr.Sync()
	if err := executeRecipe(ctx, filepath.Join(cwd, cipdRoot, "luciexe"), build); err != nil {
		logging.Errorf(ctx, "failed to execute recipe: %v", err)
	}
}
