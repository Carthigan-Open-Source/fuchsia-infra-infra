// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"go.chromium.org/luci/luciexe/exe"
)

const (
	// CIPD host to download recipes bundle from.
	cipdHost = "https://chrome-infra-packages.appspot.com"

	// CIPD installation root.
	cipdInstallRoot = "/tmp"

	// CIPD installation subdirectory for recipes bundle.
	cipdInstallDir = "recipes"

	// Max threads to use to download recipes bundle.
	// TODO: Use a smarter number.
	cipdMaxThreads = 3

	// Default integration ref to fetch, if not passed through build properties.
	defaultIntegrationRef = "HEAD"

	// Top-level step name for a bootstrapped recipe execution.
	namespace = "bootstrapped_recipe"

	// Recipe manifest filename relative to root of an integration checkout.
	recipesManifest = "infra/recipes"

	// Recipes bundle CIPD package name to use.
	recipePackageName = "fuchsia/infra/recipe_bundles/fuchsia.googlesource.com/infra/recipes"
)

func main() {
	exe.Run(bootstrapRecipe)
}
