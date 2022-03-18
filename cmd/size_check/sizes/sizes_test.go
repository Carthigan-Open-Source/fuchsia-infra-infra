// Copyright 2022 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package sizes

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseBinarySizes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		raw      map[string]interface{}
		expected map[string]int64
	}{
		{
			name: "under budgets",
			raw: map[string]interface{}{
				"componentA":             float64(30),
				"componentA.budget":      float64(50),
				"componentA.creepBudget": float64(10),
				"componentA.owner":       "owner@componentA.dev",
				"componentB":             float64(30),
				"componentB.budget":      float64(50),
				"componentB.owner":       "owner@componentB.dev",
			},
			expected: map[string]int64{
				"componentA":             30,
				"componentA.budget":      50,
				"componentA.creepBudget": 10,
				"componentB":             30,
				"componentB.budget":      50,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed := Parse(test.raw)
			if diff := cmp.Diff(test.expected, parsed); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}
