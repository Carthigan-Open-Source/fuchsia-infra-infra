# Copyright 2019 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.

load("@proto//recipes/example.proto", example_pb="recipes.example")

# See fxicfg/starlark/protos/recipes/example.proto

example = example_pb.Example(
  field_a = example_pb.Example.FieldA(
    value = 3,
  ),
)