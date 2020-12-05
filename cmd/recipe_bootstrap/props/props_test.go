// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package props

import (
	"testing"

	structpb "github.com/golang/protobuf/ptypes/struct"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

func TestRecipeVersion(t *testing.T) {
	t.Parallel()

	var tests = []struct {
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

	var tests = []struct {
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

	var tests = []struct {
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

	var tests = []struct {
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
