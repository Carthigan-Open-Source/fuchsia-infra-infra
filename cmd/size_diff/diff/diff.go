// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package diff

import (
	"fmt"
	"strings"
)

// DiffBinarySizes diffs two well-typed binary_sizes objects.
func DiffBinarySizes(binarySizes, baselineBinarySizes map[string]int64) (*Diff, error) {
	var cDiffs []*ComponentDiff
outerLoop:
	for k, v := range binarySizes {
		// The binary_sizes component metadata is denoted by well-known
		// suffixes. We want to group by components only, not metadata, so
		// filter out any entries with the well-known suffixes.
		for _, suffix := range []string{".budget", ".creepBudget"} {
			if strings.HasSuffix(k, suffix) {
				continue outerLoop
			}
		}
		component := k
		size := v

		// Skip any components which don't have a matching baseline component.
		baselineSize, ok := baselineBinarySizes[component]
		if !ok {
			continue
		}

		// Resolve budget and creep budget metadata.
		budget, ok := binarySizes[component+".budget"]
		if !ok {
			return nil, fmt.Errorf("%s: missing budget metadata", component)
		}
		creepBudget, ok := binarySizes[component+".creepBudget"]
		if !ok {
			return nil, fmt.Errorf("%s: missing creep budget metadata", component)
		}

		cDiffs = append(cDiffs, NewComponentDiff(component, baselineSize, size, budget, creepBudget))
	}

	return NewDiff(cDiffs), nil
}

// Diff is a combined diff of per-component diffs.
type Diff struct {
	// The per-component diffs.
	ComponentDiffs []*ComponentDiff `json:"component_diffs"`

	// Whether one or more budgets are exceeded.
	BudgetExceeded bool `json:"budget_exceeded"`

	// Whether one or more creep budgets are exceeded.
	CreepBudgetExceeded bool `json:"creep_budget_exceeded"`

	// The baseline build ID that was used, if applicable.
	BaselineBuildID int64 `json:"baseline_build_id,omitempty"`
}

// NewDiff constructs a Diff from a slice of ComponentDiffs.
func NewDiff(componentDiffs []*ComponentDiff) *Diff {
	var budgetExceeded bool
	for _, c := range componentDiffs {
		if c.BudgetExceeded {
			budgetExceeded = true
			break
		}
	}

	var creepBudgetExceeded bool
	for _, c := range componentDiffs {
		if c.CreepBudgetExceeded {
			creepBudgetExceeded = true
			break
		}
	}

	return &Diff{
		ComponentDiffs:      componentDiffs,
		BudgetExceeded:      budgetExceeded,
		CreepBudgetExceeded: creepBudgetExceeded,
	}
}

// ComponentDiff contains metadata of a per-component diff.
type ComponentDiff struct {
	// Name of the component.
	Name string `json:"name"`

	// Baseline size of the component in bytes.
	BaselineSize int64 `json:"baseline_size"`

	// Size of the component in bytes.
	Size int64 `json:"size"`

	// Size diff in bytes.
	SizeDiff int64 `json:"size_diff"`

	// Budget of the component in bytes.
	Budget int64 `json:"budget"`

	// Creep budget of the component in bytes.
	CreepBudget int64 `json:"creep_budget"`

	// Whether the budget is exceeded.
	BudgetExceeded bool `json:"budget_exceeded"`

	// Whether the creep budget is exceeded.
	CreepBudgetExceeded bool `json:"creep_budget_exceeded"`
}

// NewComponentDiff constructs a ComponentDiff.
func NewComponentDiff(name string, baselineSize, size, budget, creepBudget int64) *ComponentDiff {
	return &ComponentDiff{
		Name:                name,
		BaselineSize:        baselineSize,
		Size:                size,
		SizeDiff:            size - baselineSize,
		Budget:              budget,
		CreepBudget:         creepBudget,
		BudgetExceeded:      size > budget,
		CreepBudgetExceeded: size-baselineSize > creepBudget,
	}
}
