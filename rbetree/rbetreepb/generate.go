// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package rbetreepb holds the RBETree manifest message.
package rbetreepb

// GOOGLEAPIS must point at a googleapis checkout, for the imports of remote_execution.proto.
//go:generate sh -c "protoc -I. -I../../vendor/github.com/bazelbuild/remote-apis -I$GOOGLEAPIS --go_out=. --go_opt=paths=source_relative --go_opt=Mbuild/bazel/remote/execution/v2/remote_execution.proto=github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2 rbetree.proto"
