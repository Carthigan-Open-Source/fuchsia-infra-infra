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

func TestGetStringInputProperty(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build         *buildbucketpb.Build
		expectedValue string
		expectErr     bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"string": {
								Kind: &structpb.Value_StringValue{
									StringValue: "foo",
								},
							},
						},
					},
				},
			},
			expectedValue: "foo",
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
			expectedValue: "",
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"string": {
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
		value, err := GetStringInputProperty(test.build, "string")
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if value != test.expectedValue {
			t.Fatalf("expected string value %s, got %s", test.expectedValue, value)
		}
	}
}

func TestGetBoolInputProperty(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build       *buildbucketpb.Build
		expectValue bool
		expectErr   bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"bool": {
								Kind: &structpb.Value_BoolValue{
									BoolValue: true,
								},
							},
						},
					},
				},
			},
			expectValue: true,
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
			expectValue: false,
		},
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"bool": {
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
		value, err := GetBoolInputProperty(test.build, "bool")
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if value != test.expectValue {
			t.Fatalf("expected bool value %v, got %v", test.expectValue, value)
		}
	}
}

func TestSetInputProperty(t *testing.T) {
	t.Parallel()

	tests := []struct {
		build     *buildbucketpb.Build
		key       string
		value     interface{}
		expectErr bool
	}{
		{
			build: &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties: &structpb.Struct{},
				},
			},
			key:   "foo",
			value: "bar",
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
			},
			key:   "foo",
			value: "bar",
		},
	}

	for _, test := range tests {
		err := SetInputProperty(test.build, test.key, test.value)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		gotValue, err := GetStringInputProperty(test.build, test.key)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
		if test.value != gotValue {
			t.Fatalf("expected value %s, got %s", test.value, gotValue)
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
