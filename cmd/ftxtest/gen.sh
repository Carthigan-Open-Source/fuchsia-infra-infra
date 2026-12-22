#!/bin/bash
# Copyright 2023 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.

# module=PREFIX is needed to strip PREFIX off of go_package specified in .proto file
protoc --go_out=. --go_opt=module=go.fuchsia.dev/infra/cmd/ftxtest proto/{input,output}.proto
