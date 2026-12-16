// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package rbetree snapshots directory trees to RBE CAS, publishes content-addressed
// digest pointers via ABFS cacheman maps, and lazily materializes trees on casfs
// mounts via the casfs.ari_size extended attribute.
//
// See README.md in this directory for an overview.
package rbetree
