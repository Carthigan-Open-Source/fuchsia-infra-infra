// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	structpb "github.com/golang/protobuf/ptypes/struct"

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
		{
			&buildbucketpb.Build{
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
			"",
			true,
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

func TestGetIntegrationRemoteProperty(t *testing.T) {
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
							"recipe_integration_remote": {
								Kind: &structpb.Value_StringValue{
									StringValue: "https://fuchsia.googlesource.com/integration",
								},
							},
						},
					},
				},
			},
			"https://fuchsia.googlesource.com/integration",
			false,
		},
		{
			&buildbucketpb.Build{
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
			"",
			false,
		},
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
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
							"recipe_integration_remote": {
								Kind: &structpb.Value_NumberValue{
									NumberValue: 123,
								},
							},
						},
					},
				},
			},
			"",
			true,
		},
	}

	for _, test := range tests {
		version, err := getIntegrationRemoteProperty(test.build)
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
		build     *buildbucketpb.Build
		version   string
		expectErr bool
	}{
		{
			&buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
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
			"foo",
			false,
		},
	}

	for _, test := range tests {
		err := setRecipeVersionProperty(test.build, test.version)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		gotVersion, err := getRecipeVersionProperty(test.build)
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
