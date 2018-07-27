// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package testexec

// ShardEnvironment represents the complete environment for a given shard.
type ShardEnvironment struct {
	// Device represents the hardware environment that this test shard
	// will execute in.
	Device DeviceSpec `json:"device,omitempty"`
}

// Shards is a JSON representation of a set of shards, used for serialization.
type Shards struct {
	// Shards is a list of test shards.
	Shards []*Shard `json:"shards"`
}

// Shard represents a set of tests with a common execution environment.
type Shard struct {
	// Name is the identifier for the shard.
	Name string `json:"name"`

	// Tests is the set of test to be executed in this shard.
	Tests []Test `json:"tests"`

	// Env is a generalized notion of the execution environment for the shard.
	Env ShardEnvironment `json:"env"`
}
