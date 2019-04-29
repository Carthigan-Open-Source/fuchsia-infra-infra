// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package fxicfg

import (
	"testing"

	protos "fuchsia.googlesource.com/infra/infra/fxicfg/starlark/protos/recipes"
	"github.com/golang/protobuf/proto"
	luci "go.chromium.org/luci/starlark/interpreter"
	"go.chromium.org/luci/starlark/starlarkproto"
)

// Default name of the starlark file to execute first.
const entrypoint = "main.star"

// This is a minimal test to verify that the Generator keeps working.
func TestSmokeTestGenerate(t *testing.T) {
	srcs := make(map[string]string)
	srcs[entrypoint] = `
load("//configs/example.star", example="example")
output = example`

	srcs["configs/example.star"] = `
load("@proto//recipes/example.proto", example_pb="recipes.example")

# See fxicfg/starlark/protos/recipes/example.proto
example = example_pb.Example(
	field_a = example_pb.Example.FieldA(
	value = 3,
	))`

	_, globals, err := Generate(luci.MemoryLoader(srcs), entrypoint)
	if err != nil {
		t.Fatal(err)
	}
	message := globals["output"].(*starlarkproto.Message)
	pb, err := message.ToProto()
	if err != nil {
		t.Fatal(err)
	}

	actual := pb.(*protos.Example)
	expected := &protos.Example{
		FieldA: &protos.Example_FieldA{
			Value: 3,
		},
	}

	if !proto.Equal(actual, expected) {
		t.Errorf("wanted:\n%v\ngot:\n%v", expected, actual)
	}
}

// TODO(kjharland): Refactor so that this test's dependency on Generate() is acyclic and
// this test case can live in the builtins/ package.
func TestBuiltinSetOutputDir(t *testing.T) {
	tests := []struct {
		name string
		// The layout of starlark files. entrypoint is executed as the entrypoint.
		sources           map[string]string
		expectErr         bool
		expectedOutputDir string
	}{
		{
			name: "should err if set_output_dir is called twice",
			sources: map[string]string{
				entrypoint: `
fxicfg.set_output_dir("output_a")
fxicfg.set_output_dir("output_b")
`,
			},
			expectErr: true,
		},
		{
			name: "should set the output directory",
			sources: map[string]string{entrypoint: `
fxicfg.set_output_dir("output_a")
`,
			},
			expectedOutputDir: "output_a",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, _, err := Generate(luci.MemoryLoader(tt.sources), entrypoint)
			switch {
			case err != nil && !tt.expectErr:
				t.Errorf("unexpected error: %v", err)
				return
			case err == nil && tt.expectErr:
				t.Error("wanted an error but got nil")
				return
			case err != nil && tt.expectErr:
				return
			}

			expected := tt.expectedOutputDir
			actual := state.OutputDir
			if expected != actual {
				t.Errorf("wanted output dir %q but got %q", expected, actual)
			}
		})
	}
}
