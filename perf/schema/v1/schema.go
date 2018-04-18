// Copyright 2017 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package schema implements the schema for Fuchsia's performance test output.
// See the specification at:
//
// https://fuchsia.googlesource.com/zircon/+/master/system/ulib/perftest/performance-results-schema.json.
package schema

// BenchmarkData represents a single benchmark measurement.
type BenchmarkData struct {
	Label   string   `json:"label"`
	Unit    string   `json:"unit"`
	Samples []Sample `json:"samples"`
}

// Sample is a collection of sample values for BenchmarkData.
type Sample struct {
	Label  string    `json:"label"`
	Values []float64 `json:"values"`
}
