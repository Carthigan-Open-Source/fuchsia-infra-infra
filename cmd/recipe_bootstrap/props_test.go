// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	structpb "github.com/golang/protobuf/ptypes/struct"
	"go.chromium.org/luci/luciexe/exe"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

func TestGetRecipeVersionProperty(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		build           *buildbucketpb.Build
		expectedVersion string
		expectErr       bool
	}{
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_version": {
								Kind: &structpb.Value_StringValue{
									StringValue: "foo",
								},
							},
						},
					},
				},
			},
			"foo",
			false,
		},
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_version": {
								Kind: &structpb.Value_StringValue{
									StringValue: "",
								},
							},
						},
					},
				},
			},
			"",
			false,
		},
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"other": {
								Kind: &structpb.Value_StringValue{
									StringValue: "foo",
								},
							},
						},
					},
				},
			},
			"",
			false,
		},
	}

	for _, test := range tests {
		version, err := getRecipeVersionProperty(test.build)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if version != test.expectedVersion {
			t.Fatalf("expected version %s, got %s", test.expectedVersion, version)
		}
	}
}

func TestSetRecipeVersionProperty(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		build   *buildbucketpb.Build
		version string
	}{
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
				Output: &buildbucketpb.Build_Output{
					Properties: &structpb.Struct{},
				},
			},
			"foo",
		},
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_version": {
								Kind: &structpb.Value_StructValue{
									StructValue: &structpb.Struct{
										Fields: map[string]*structpb.Value{
											"recipe_version": {Kind: &structpb.Value_StringValue{
												StringValue: "",
											}},
										},
									},
								},
							},
						},
					},
				},
				Output: &buildbucketpb.Build_Output{
					Properties: &structpb.Struct{},
				},
			},
			"foo",
		},
	}

	for _, test := range tests {
		err := setRecipeVersionProperty(test.build, test.version)
		if err != nil {
			t.Fatalf("got unexpected error setting recipe version: %v", err)
		}
		var gotVersion string
		if err := exe.ParseProperties(test.build.Output.Properties, map[string]interface{}{
			"recipe_version": &gotVersion,
		}); err != nil {
			t.Fatalf("got unexpected error parsing input version: %v", err)
		}
		if test.version != gotVersion {
			t.Fatalf("expected input version %s, got %s", test.version, gotVersion)
		}
		if err := exe.ParseProperties(test.build.Output.Properties, map[string]interface{}{
			"recipe_version": &gotVersion,
		}); err != nil {
			t.Fatalf("got unexpected error parsing output version: %v", err)
		}
		if test.version != gotVersion {
			t.Fatalf("expected output version %s, got %s", test.version, gotVersion)
		}
	}
}
