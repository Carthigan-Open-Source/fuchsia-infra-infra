// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"go.chromium.org/luci/luciexe/exe"
)

const (
	// Root dir to ensure recipes bundle CIPD package.
	cipdRoot = "rb"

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
