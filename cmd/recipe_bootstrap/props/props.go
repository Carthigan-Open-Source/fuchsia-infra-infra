// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package props

import (
	structpb "github.com/golang/protobuf/ptypes/struct"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/luciexe/exe"
)

// Initialize the build output properties struct if nil.
func InitOutputProperties(build *buildbucketpb.Build) {
	if build.Output == nil {
		build.Output = &buildbucketpb.Build_Output{}
	}
	if build.Output.Properties == nil {
		build.Output.Properties = &structpb.Struct{}
	}
}

// Gets recipe version from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func RecipeVersion(build *buildbucketpb.Build) (string, error) {
	var rv string
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": &rv,
	}); err != nil {
		return "", err
	}
	return rv, nil
}

// Sets recipe version property on Build.Input.Properties.
func SetRecipeVersion(build *buildbucketpb.Build, version string) error {
	return exe.WriteProperties(build.Input.Properties, map[string]interface{}{
		"recipe_version": version,
	})
}

// Sets input properties property on Build.Output.Properties.
func SetInputToOutput(build *buildbucketpb.Build) error {
	return exe.WriteProperties(build.Output.Properties, map[string]interface{}{
		"input_properties": build.Input.Properties,
	})
}

// Gets recipe_integration_remote property from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func IntegrationRemote(build *buildbucketpb.Build) (string, error) {
	var remote string
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipe_integration_remote": &remote,
	}); err != nil {
		return "", err
	}
	return remote, nil
}

// Gets recipe_host_override property from Build.Input.Properties.
// If property was not set, returns empty string and a nil error.
func RecipesHostOverride(build *buildbucketpb.Build) (string, error) {
	var host string
	if err := exe.ParseProperties(build.Input.Properties, map[string]interface{}{
		"recipes_host_override": &host,
	}); err != nil {
		return "", err
	}
	return host, nil
}
