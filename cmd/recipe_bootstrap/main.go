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
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/golang/protobuf/proto"
	"go.fuchsia.dev/infra/cmd/build_init/checkout"
	rbc "go.fuchsia.dev/infra/cmd/recipe_bootstrap/checkout"
	"go.fuchsia.dev/infra/cmd/recipe_bootstrap/manifest"
	"go.fuchsia.dev/infra/cmd/recipe_bootstrap/props"

	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

const (
	// Default integration ref to fetch, if not passed through build properties.
	defaultIntegrationRef = "HEAD"

	// Default integration.git remote, for when build has no input, e.g. when
	// the build is manually triggered with LUCI scheduler.
	defaultIntegrationRemote = "https://fuchsia.googlesource.com/integration"

	// Recipe manifest filename relative to root of an integration checkout.
	recipesManifest = "infra/recipes"

	// Recipes.git remote.
	recipesRemote = "https://fuchsia.googlesource.com/infra/recipes"

	// Default timeout for checkout operations.
	defaultCheckoutTimeout = 5 * time.Minute
)

// ensureInput ensures that the incoming build input always has either a
// GitilesCommit or a GitilesChange.
//
// If the build input has neither, set Build.Input.GitilesCommit to the
// integration remote at HEAD. HEAD will be resolved during recipe resolution.
//
// Integration remote is either the default set in this file, or the override
// set by the input property `recipe_integration_remote`.
func ensureBuildInput(build *buildbucketpb.Build) error {
	if len(build.Input.GerritChanges) > 0 || build.Input.GitilesCommit != nil {
		return nil
	}
	remote, err := props.IntegrationRemote(build)
	if err != nil {
		return fmt.Errorf("failed to resolve recipe_integration_remote property: %v", err)
	}
	if remote == "" {
		remote = defaultIntegrationRemote
	}
	return rbc.SetGitilesCommit(build.Input, remote, defaultIntegrationRef)
}

// resolveRecipeVersion resolves the recipe version to use, ensuring that it
// is set in Build.Input.Properties.
//
// If the recipe version is not already set in Build.Input.Properties, and the
// recipes repo is under test, this function sets the recipe version property
// to the recipes patchset.
//
// Otherwise, this function does a checkout and sets the recipe version property.
func resolveRecipeVersion(ctx context.Context, build *buildbucketpb.Build) error {
	recipeVersion, err := props.RecipeVersion(build)
	if err != nil {
		return err
	}
	// If the recipe version property is already set, we're done.
	if recipeVersion != "" {
		return nil
	}
	// If the recipes repo is under test, set the recipe version to the patchset.
	if len(build.Input.GerritChanges) > 0 {
		ok, err := rbc.IsRecipeChange(build.Input.GerritChanges[0], recipesRemote)
		if err != nil {
			return err
		} else if ok {
			return props.SetRecipeVersion(build, checkout.GitilesChangeRef(*build.Input.GerritChanges[0]))
		}
	}
	// Otherwise, resolve the recipe version from the checkout.
	integrationURL, err := rbc.ResolveIntegrationURL(build.Input)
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
	tctx, cancel := context.WithTimeout(ctx, defaultCheckoutTimeout)
	defer cancel()
	if err := checkout.Checkout(tctx, *build.Input, *integrationURL, defaultIntegrationRef, dir); err != nil {
		return fmt.Errorf("failed to checkout: %v", err)
	}
	manifestXML, err := os.Open(filepath.Join(dir, recipesManifest))
	if err != nil {
		return err
	}
	defer manifestXML.Close()
	proj, err := manifest.ResolveRecipesProject(manifestXML, recipesRemote)
	if err != nil {
		return err
	}
	return props.SetRecipeVersion(build, proj.Revision)
}

// checkoutRecipes checks out the recipes.git repo in dir at the revision
// specified by Build.Input.Properties.
func checkoutRecipes(ctx context.Context, dir string, build *buildbucketpb.Build) error {
	recipeVersion, err := props.RecipeVersion(build)
	if err != nil {
		return err
	}
	if recipeVersion == "" {
		return errors.New("recipe_version property is unexpectedly empty")
	}
	recipesURL, err := url.Parse(recipesRemote)
	if err != nil {
		return fmt.Errorf("could not parse URL %s", recipesRemote)
	}
	input := buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{
			Host:    recipesURL.Host,
			Project: strings.TrimLeft(recipesURL.Path, "/"),
			Id:      recipeVersion,
		},
	}
	tctx, cancel := context.WithTimeout(ctx, defaultCheckoutTimeout)
	defer cancel()
	if err := checkout.Checkout(tctx, input, *recipesURL, "", dir); err != nil {
		return fmt.Errorf("failed to checkout: %v", err)
	}
	return nil
}

// executeRecipe exec's `recipes.py luciexe`, passing build.proto through stdin.
func executeRecipe(ctx context.Context, dir string, build *buildbucketpb.Build) error {
	cmd := exec.CommandContext(ctx, path.Join(dir, "recipes.py"), "luciexe")
	inputData, err := proto.Marshal(build)
	if err != nil {
		return fmt.Errorf("could not marshal input build: %v", err)
	}
	cmd.Stdin = bytes.NewBuffer(inputData)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// fail logs an error and returns exit code 1.
func fail(ctx context.Context, reason string) {
	logging.Errorf(ctx, reason)
	os.Exit(1)
}

func main() {
	ctx := context.Background()
	ctx = gologger.StdConfig.Use(ctx)
	data, err := ioutil.ReadAll(os.Stdin)
	if err != nil {
		fail(ctx, fmt.Sprintf("failed to read build.proto from stdin: %v", err))
	}
	build := &buildbucketpb.Build{}
	if err := proto.Unmarshal(data, build); err != nil {
		fail(ctx, fmt.Sprintf("failed to unmarshal build.proto from stdin: %v", err))
	}
	if err := ensureBuildInput(build); err != nil {
		fail(ctx, fmt.Sprintf("failed to ensure build has input: %v", err))
	}
	if err := resolveRecipeVersion(ctx, build); err != nil {
		fail(ctx, fmt.Sprintf("failed to resolve recipe version: %v", err))
	}
	// Do recipes checkout in a temporary directory to avoid checkout conflicts
	// with the recipe's working directory.
	cwd, err := os.Getwd()
	if err != nil {
		fail(ctx, fmt.Sprintf("failed to get working directory: %v", err))
	}
	dir, err := ioutil.TempDir(cwd, "recipes-checkout")
	if err != nil {
		fail(ctx, fmt.Sprintf("failed to get create tempdir: %v", err))
	}
	defer os.RemoveAll(dir)
	if err := checkoutRecipes(ctx, dir, build); err != nil {
		fail(ctx, fmt.Sprintf("failed to download recipe bundle: %v", err))
	}
	os.Stderr.Sync()
	if err := executeRecipe(ctx, dir, build); err != nil {
		fail(ctx, fmt.Sprintf("failed to execute recipe: %v", err))
	}
}
