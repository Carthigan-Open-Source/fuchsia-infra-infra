// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package props

import (
	"testing"

	structpb "github.com/golang/protobuf/ptypes/struct"
	"github.com/google/go-cmp/cmp"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/luciexe/exe"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestInitOutputProperties(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build *buildbucketpb.Build
	}{
		{
			build: &buildbucketpb.Build{},
		},
		{
			build: &buildbucketpb.Build{
				Output: &buildbucketpb.Build_Output{
					GitilesCommit: &buildbucketpb.GitilesCommit{},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Output: &buildbucketpb.Build_Output{
					Properties: &structpb.Struct{},
				},
			},
		},
	}

	for _, test := range tests {
		InitOutputProperties(test.build)
		if test.build.Output.Properties == nil {
			t.Fatalf("expected output properties to be not nil but got nil, build.Output: %s", test.build.Output)
		}
	}
}

func TestRecipeVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build           *buildbucketpb.Build
		expectedVersion string
		expectErr       bool
	}{
		{
			build: &buildbucketpb.Build{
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
			expectedVersion: "foo",
		},
		{
			build: &buildbucketpb.Build{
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
		},
		{
			build: &buildbucketpb.Build{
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
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_version": {
								Kind: &structpb.Value_NumberValue{
									NumberValue: 123,
								},
							},
						},
					},
				},
			},
			expectErr: true,
		},
	}

	for _, test := range tests {
		version, err := RecipeVersion(test.build)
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

func TestIntegrationRemote(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build     *buildbucketpb.Build
		expected  string
		expectErr bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_integration_remote": {
								Kind: &structpb.Value_StringValue{
									StringValue: "https://fuchsia.googlesource.com/integration",
								},
							},
						},
					},
				},
			},
			expected: "https://fuchsia.googlesource.com/integration",
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_integration_remote": {
								Kind: &structpb.Value_StringValue{
									StringValue: "",
								},
							},
						},
					},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipe_integration_remote": {
								Kind: &structpb.Value_NumberValue{
									NumberValue: 123,
								},
							},
						},
					},
				},
			},
			expectErr: true,
		},
	}

	for _, test := range tests {
		remote, err := IntegrationRemote(test.build)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if remote != test.expected {
			t.Fatalf("expected remote %s, got %s", test.expected, remote)
		}
	}
}

func TestRecipesHostOverride(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build     *buildbucketpb.Build
		expected  string
		expectErr bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipes_host_override": {
								Kind: &structpb.Value_StringValue{
									StringValue: "fuchsia.googlesource.com",
								},
							},
						},
					},
				},
			},
			expected: "fuchsia.googlesource.com",
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipes_host_override": {
								Kind: &structpb.Value_StringValue{
									StringValue: "",
								},
							},
						},
					},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"recipes_host_override": {
								Kind: &structpb.Value_NumberValue{
									NumberValue: 123,
								},
							},
						},
					},
				},
			},
			expectErr: true,
		},
	}

	for _, test := range tests {
		host, err := RecipesHostOverride(test.build)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if host != test.expected {
			t.Fatalf("expected host %s, got %s", test.expected, host)
		}
	}
}

func TestSetRecipeVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build     *buildbucketpb.Build
		version   string
		expectErr bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
			version: "foo",
		},
		{
			build: &buildbucketpb.Build{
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
			},
			version: "foo",
		},
	}

	for _, test := range tests {
		err := SetRecipeVersion(test.build, test.version)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		gotVersion, err := RecipeVersion(test.build)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if test.version != gotVersion {
			t.Fatalf("expected version %s, got %s", test.version, gotVersion)
		}
	}
}

func TestSetInputToOutput(t *testing.T) {

	t.Parallel()

	tests := []struct {
		build     *buildbucketpb.Build
		expectErr bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
				Output: &buildbucketpb.Build_Output{
					Properties: &structpb.Struct{},
				},
			},
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"foo": {
								Kind: &structpb.Value_StructValue{
									StructValue: &structpb.Struct{
										Fields: map[string]*structpb.Value{
											"foo": {Kind: &structpb.Value_StringValue{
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
		},
	}

	for _, test := range tests {
		err := SetInputToOutput(test.build)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		var got *structpb.Struct
		if err := exe.ParseProperties(test.build.Output.Properties, map[string]interface{}{
			"input_properties": &got,
		}); err != nil {
			t.Fatalf("got unexpected error %v", err)
		}
		if diff := cmp.Diff(test.build.Input.Properties, got, protocmp.Transform()); diff != "" {
			t.Errorf("SetInputToOutput() sets unexpected difference in output properties (-want +got):\n%s", diff)
		}
	}
}
