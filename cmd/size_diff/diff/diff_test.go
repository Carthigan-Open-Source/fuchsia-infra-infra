// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package diff

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDiffBinarySizes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                string
		baselineBinarySizes map[string]int64
		binarySizes         map[string]int64
		expectErr           bool
		expected            *Diff
	}{
		{
			name: "under budgets",
			baselineBinarySizes: map[string]int64{
				"componentA": 25,
				// These should be ignored. The budgets are determined by
				// binarySizes.
				"componentA.budget":      1,
				"componentA.creepBudget": 1,
				// componentB should be ignored completely. We only care about
				// components in binarySizes.
				"componentB":             25,
				"componentB.budget":      1,
				"componentB.creepBudget": 1,
			},
			binarySizes: map[string]int64{
				"componentA":             30,
				"componentA.budget":      50,
				"componentA.creepBudget": 10,
			},
			expectErr: false,
			expected: &Diff{
				ComponentDiffs: []*ComponentDiff{
					{
						Name:                "componentA",
						BaselineSize:        25,
						Size:                30,
						SizeDiff:            5,
						Budget:              50,
						CreepBudget:         10,
						BudgetExceeded:      false,
						CreepBudgetExceeded: false,
					},
				},
				BudgetExceeded:      false,
				CreepBudgetExceeded: false,
			},
		},
		{
			name: "over creep budget",
			baselineBinarySizes: map[string]int64{
				"componentA":             25,
				"componentA.budget":      1,
				"componentA.creepBudget": 1,
				"componentB":             25,
				"componentB.budget":      1,
				"componentB.creepBudget": 1,
			},
			binarySizes: map[string]int64{
				"componentA":             30,
				"componentA.budget":      50,
				"componentA.creepBudget": 1,
			},
			expectErr: false,
			expected: &Diff{
				ComponentDiffs: []*ComponentDiff{
					{
						Name:                "componentA",
						BaselineSize:        25,
						Size:                30,
						SizeDiff:            5,
						Budget:              50,
						CreepBudget:         1,
						BudgetExceeded:      false,
						CreepBudgetExceeded: true,
					},
				},
				BudgetExceeded:      false,
				CreepBudgetExceeded: true,
			},
		},
		{
			name: "skipped pairing",
			baselineBinarySizes: map[string]int64{
				"componentA":             25,
				"componentA.budget":      1,
				"componentA.creepBudget": 1,
				"componentB":             25,
				"componentB.budget":      1,
				"componentB.creepBudget": 1,
			},
			binarySizes: map[string]int64{
				"componentA":             30,
				"componentA.budget":      50,
				"componentA.creepBudget": 10,
				"componentC":             30,
				"componentC.budget":      50,
				"componentC.creepBudget": 10,
			},
			expectErr: false,
			expected: &Diff{
				ComponentDiffs: []*ComponentDiff{
					{
						Name:                "componentA",
						BaselineSize:        25,
						Size:                30,
						SizeDiff:            5,
						Budget:              50,
						CreepBudget:         10,
						BudgetExceeded:      false,
						CreepBudgetExceeded: false,
					},
				},
				BudgetExceeded:      false,
				CreepBudgetExceeded: false,
			},
		},
		{
			name: "missing budget",
			baselineBinarySizes: map[string]int64{
				"componentA":             25,
				"componentA.budget":      1,
				"componentA.creepBudget": 1,
			},
			binarySizes: map[string]int64{
				"componentA":             30,
				"componentA.creepBudget": 10,
			},
			expectErr: true,
			expected:  nil,
		},
		{
			name: "missing creep budget",
			baselineBinarySizes: map[string]int64{
				"componentA":             25,
				"componentA.budget":      1,
				"componentA.creepBudget": 1,
			},
			binarySizes: map[string]int64{
				"componentA":        30,
				"componentA.budget": 50,
			},
			expectErr: true,
			expected:  nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, err := DiffBinarySizes(test.binarySizes, test.baselineBinarySizes)
			if err != nil {
				if test.expectErr {
					return
				}
				t.Fatalf("got unexpected error: %v", err)
			} else if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
			if diff := cmp.Diff(test.expected, d); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNewDiff(t *testing.T) {
	t.Parallel()

	componentDiffs := []*ComponentDiff{
		{
			Name:                "componentA",
			BaselineSize:        25,
			Size:                35,
			SizeDiff:            10,
			Budget:              30,
			CreepBudget:         15,
			BudgetExceeded:      true,
			CreepBudgetExceeded: false,
		},
		{
			Name:                "componentB",
			BaselineSize:        25,
			Size:                45,
			SizeDiff:            20,
			Budget:              50,
			CreepBudget:         10,
			BudgetExceeded:      false,
			CreepBudgetExceeded: true,
		},
		{
			Name:                "componentC",
			BaselineSize:        25,
			Size:                45,
			SizeDiff:            20,
			Budget:              40,
			CreepBudget:         10,
			BudgetExceeded:      true,
			CreepBudgetExceeded: true,
		},
	}
	tests := []struct {
		name           string
		componentDiffs []*ComponentDiff
		expected       *Diff
	}{
		{
			name:           "over absolute budget",
			componentDiffs: componentDiffs[0:1],
			expected: &Diff{
				ComponentDiffs:      componentDiffs[0:1],
				BudgetExceeded:      true,
				CreepBudgetExceeded: false,
			},
		},
		{
			name:           "over creep budget",
			componentDiffs: componentDiffs[1:2],
			expected: &Diff{
				ComponentDiffs:      componentDiffs[1:2],
				BudgetExceeded:      false,
				CreepBudgetExceeded: true,
			},
		},
		{
			name:           "over absolute and creep budgets",
			componentDiffs: componentDiffs,
			expected: &Diff{
				ComponentDiffs:      componentDiffs,
				BudgetExceeded:      true,
				CreepBudgetExceeded: true,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d := NewDiff(test.componentDiffs)
			if diff := cmp.Diff(test.expected, d); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNewComponentDiff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		componentName string
		baselineSize  int64
		size          int64
		budget        int64
		creepBudget   int64
		expected      *ComponentDiff
	}{
		{
			name:          "under budgets",
			componentName: "componentA",
			baselineSize:  25,
			size:          30,
			budget:        50,
			creepBudget:   10,
			expected: &ComponentDiff{
				Name:                "componentA",
				BaselineSize:        25,
				Size:                30,
				SizeDiff:            5,
				Budget:              50,
				CreepBudget:         10,
				BudgetExceeded:      false,
				CreepBudgetExceeded: false,
			},
		},
		{
			name:          "over absolute budget",
			componentName: "componentA",
			baselineSize:  25,
			size:          35,
			budget:        30,
			creepBudget:   15,
			expected: &ComponentDiff{
				Name:                "componentA",
				BaselineSize:        25,
				Size:                35,
				SizeDiff:            10,
				Budget:              30,
				CreepBudget:         15,
				BudgetExceeded:      true,
				CreepBudgetExceeded: false,
			},
		},
		{
			name:          "over creep budget",
			componentName: "componentA",
			baselineSize:  25,
			size:          45,
			budget:        50,
			creepBudget:   10,
			expected: &ComponentDiff{
				Name:                "componentA",
				BaselineSize:        25,
				Size:                45,
				SizeDiff:            20,
				Budget:              50,
				CreepBudget:         10,
				BudgetExceeded:      false,
				CreepBudgetExceeded: true,
			},
		},
		{
			name:          "over absolute and creep budgets",
			componentName: "componentA",
			baselineSize:  25,
			size:          45,
			budget:        40,
			creepBudget:   10,
			expected: &ComponentDiff{
				Name:                "componentA",
				BaselineSize:        25,
				Size:                45,
				SizeDiff:            20,
				Budget:              40,
				CreepBudget:         10,
				BudgetExceeded:      true,
				CreepBudgetExceeded: true,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cd := NewComponentDiff(test.componentName, test.baselineSize, test.size, test.budget, test.creepBudget)
			if diff := cmp.Diff(test.expected, cd); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}
