// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"go.chromium.org/luci/luciexe/exe"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

// Gets recipe version from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func getRecipeVersionProperty(build *buildbucketpb.Build) (string, error) {
	var rv string
	err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": &rv,
	})
	if err != nil {
		return "", err
	}
	return rv, nil
}

// Sets recipe version property on Build.Input.Properties and Build.Output.Properties.
// Input is set so recipe can read it, and pass it to children.
// Output is set so LUCI UI will show it.
func setRecipeVersionProperty(build *buildbucketpb.Build, version string) error {
	if err := exe.WriteProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": version,
	}); err != nil {
		return err
	}
	return exe.WriteProperties(build.Output.Properties, map[string]interface{}{
		"recipe_version": version,
	})
}
