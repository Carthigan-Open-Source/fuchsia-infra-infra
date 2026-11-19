// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestTarjan(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name  string
		graph map[int]map[int]struct{}
		want  [][]int
	}

	tests := []testCase{
		{
			name:  "empty graph",
			graph: map[int]map[int]struct{}{},
			want:  [][]int{},
		},
		{
			name: "single node graph",
			graph: map[int]map[int]struct{}{
				1: {},
			},
			want: [][]int{{1}},
		},
		{
			name: "simple directed cycle",
			graph: map[int]map[int]struct{}{
				1: {2: {}, 3: {}},
				2: {3: {}},
				3: {1: {}},
			},
			want: [][]int{{1, 2, 3}},
		},
		{
			name: "graph with multiple strongly connected components",
			graph: map[int]map[int]struct{}{
				1: {2: {}},
				2: {3: {}},
				3: {1: {}},
				4: {5: {}, 1: {}},
				5: {4: {}},
				6: {5: {}},
			},
			want: [][]int{
				{1, 2, 3},
				{4, 5},
				{6},
			},
		},
		{
			name: "larger graph",
			graph: map[int]map[int]struct{}{
				1: {2: {}, 3: {}},
				2: {4: {}},
				3: {5: {}},
				4: {3: {}},
				5: {2: {}},
			},
			want: [][]int{{2, 3, 4, 5}, {1}},
		},
		{
			name: "graph with self-loop",
			graph: map[int]map[int]struct{}{
				1: {1: {}},
			},
			want: [][]int{{1}},
		},
		{
			name: "deterministic child traversal order",
			graph: map[int]map[int]struct{}{
				1: {4: {}, 2: {}, 3: {}},
				2: {},
				3: {},
				4: {},
			},
			want: [][]int{{2}, {3}, {4}, {1}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := stronglyConnectedComponents(tc.graph)

			// Ordering of items within each component doesn't matter, so sort
			// for determinism.
			for _, component := range got {
				slices.Sort(component)
			}

			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("tarjan returned wrong result (-want +got):\n%s", diff)
			}
		})
	}
}
