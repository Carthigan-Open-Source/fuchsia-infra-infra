// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package fxicfg

import (
	"os"
	"path/filepath"
	"testing"

	protos "fuchsia.googlesource.com/infra/infra/fxicfg/starlark/protos/recipes"
	"github.com/golang/protobuf/proto"
	"go.chromium.org/luci/starlark/starlarkproto"
)

// This is a minimal test to verify that the Generator keeps working. It expects
// testdata/main.star to produce a protobuf message as a global named "output"
// with the proper structure.
func TestSmokeTestGenerate(t *testing.T) {
	wd, _ := os.Getwd()
	entrypoint := filepath.Join(wd, "testdata", "main.star")
	root, main := filepath.Dir(entrypoint), filepath.Base(entrypoint)
	globals, err := Generate(root, main)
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
