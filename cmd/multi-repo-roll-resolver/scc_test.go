// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"slices"
	"testing"

	mapset "github.com/deckarep/golang-set/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestTarjan(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name  string
		graph map[int]mapset.Set[int]
		want  [][]int
	}

	tests := []testCase{
		{
			name:  "empty graph",
			graph: map[int]mapset.Set[int]{},
			want:  [][]int{},
		},
		{
			name: "single node graph",
			graph: map[int]mapset.Set[int]{
				1: mapset.NewSet[int](),
			},
			want: [][]int{{1}},
		},
		{
			name: "simple directed cycle",
			graph: map[int]mapset.Set[int]{
				1: mapset.NewSet(2, 3),
				2: mapset.NewSet(3),
				3: mapset.NewSet(1),
			},
			want: [][]int{{1, 2, 3}},
		},
		{
			name: "graph with multiple strongly connected components",
			graph: map[int]mapset.Set[int]{
				1: mapset.NewSet(2),
				2: mapset.NewSet(3),
				3: mapset.NewSet(1),
				4: mapset.NewSet(5, 1),
				5: mapset.NewSet(4),
				6: mapset.NewSet(5),
			},
			want: [][]int{
				{1, 2, 3},
				{4, 5},
				{6},
			},
		},
		{
			name: "larger graph",
			graph: map[int]mapset.Set[int]{
				1: mapset.NewSet(2, 3),
				2: mapset.NewSet(4),
				3: mapset.NewSet(5),
				4: mapset.NewSet(3),
				5: mapset.NewSet(2),
			},
			want: [][]int{{2, 3, 4, 5}, {1}},
		},
		{
			name: "graph with self-loop",
			graph: map[int]mapset.Set[int]{
				1: mapset.NewSet(1),
			},
			want: [][]int{{1}},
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
