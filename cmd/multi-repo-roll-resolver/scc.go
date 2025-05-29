// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"cmp"
	"maps"
	"slices"

	mapset "github.com/deckarep/golang-set/v2"
)

// stronglyConnectedComponents implements Tarjan's algorithm to find "strongly
// connected components" in a directed graph, i.e. groups of nodes such that
// every node in each group is reachable from every other node in the group.
// https://en.wikipedia.org/wiki/Tarjan%27s_strongly_connected_components_algorithm
//
// In roller terms (where graph nodes are commits and edges are dependencies),
// if a group of commits form a strongly connected component then all of those
// commits must be rolled together in a single roll commit.
func stronglyConnectedComponents[T cmp.Ordered](graph map[T]mapset.Set[T]) [][]T {
	var index int
	var stack []T

	indices := make(map[T]int)
	lowLinks := make(map[T]int)

	var output [][]T

	// Predefine so it can be called recursively.
	var strongConnect func(node T)

	strongConnect = func(node T) {
		indices[node] = index
		lowLinks[node] = index
		index++

		stack = append(stack, node)

		for _, child := range mapset.Sorted(graph[node]) {
			if _, ok := indices[child]; !ok {
				strongConnect(child)
				lowLinks[node] = min(lowLinks[node], lowLinks[child])
			} else if slices.Contains(stack, child) {
				lowLinks[node] = min(lowLinks[node], indices[child])
			}
		}

		if lowLinks[node] == indices[node] {
			var component []T
			for {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				component = append(component, top)
				if top == node {
					break
				}
			}
			output = append(output, component)
		}
	}

	// Sort map keys for determinism.
	nodes := slices.Collect(maps.Keys(graph))
	slices.Sort(nodes)

	for _, node := range nodes {
		if _, ok := indices[node]; !ok {
			strongConnect(node)
		}
	}

	return output
}
