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
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": &rv,
	}); err != nil {
		return "", err
	}
	return rv, nil
}

// Sets recipe version property on Build.Input.Properties.
func setRecipeVersionProperty(build *buildbucketpb.Build, version string) error {
	return exe.WriteProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": version,
	})
}

// Gets recipe_integration_remote property from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func getIntegrationRemoteProperty(build *buildbucketpb.Build) (string, error) {
	var remote string
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipe_integration_remote": &remote,
	}); err != nil {
		return "", err
	}
	return remote, nil
}
