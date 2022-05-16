// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"fmt"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/proto/git"
	"golang.org/x/exp/maps"
)

// suspectCommit represents a commit that is being considered as a potential
// culprit.
type suspectCommit struct {
	CommitInfo     *git.Commit
	GerritChange   *buildbucketpb.GerritChange
	CommitPosition int
	AffectedTest   bool
	// TODO(olivernewman): Only consider tags that appear in a small subset of
	// test names. Tags like "test" or "fuchsia" should not be considered.
	TagMatchesTest bool
	// For each CI builder where the test is failing, the number of builds
	// containing this commit that passed before the first failed build.
	// If the first failure was *before* the commit landed, the value will be
	// negative.
	BlamelistDistances map[string]int
}

func (c *suspectCommit) gerritURL() string {
	return fmt.Sprintf(
		"https://%s/c/%s/+/%d",
		c.GerritChange.Host,
		c.GerritChange.Project,
		c.GerritChange.Change,
	)
}

// score computes the 0-100 culprit score of the change, where a higher number
// means the commit is more likely to be the cause of the failure mode in
// question.
func (c *suspectCommit) score() int {
	var total, possible int
	for _, feature := range c.features() {
		if feature.score < 0 || feature.score > 100 {
			fmt.Printf("warning: score is out of range for change %s: %+v\n", c.gerritURL(), feature)
			if feature.score < 0 {
				feature.score = 0
			} else if feature.score > 100 {
				feature.score = 100
			}
		}
		// TODO: also take into account how rare it is for a suspect commit to
		// have a high score for this feature. We might want to lower the
		// weighting for features where many suspects are determined to have the
		// same score.
		total += feature.score * feature.weight
		possible += 100 * feature.weight
	}
	return (100 * total) / possible
}

// features returns all the individually computed feature scores from the
// various data sources used to assess the suspect commit.
func (c *suspectCommit) features() []culpritFeature {
	var affectedScore int
	if c.AffectedTest {
		affectedScore = 100
	}
	var tagMatchesScore int
	if c.TagMatchesTest {
		tagMatchesScore = 100
	}
	return []culpritFeature{
		{
			name:   "blamelist distances",
			score:  scoreBlamelistDistances(maps.Values(c.BlamelistDistances)),
			weight: 4,
		},
		{
			name:   "test affected by change",
			score:  affectedScore,
			weight: 3,
		},
		{
			name:   "commit tag matches test name",
			score:  tagMatchesScore,
			weight: 1,
		},
	}
}
