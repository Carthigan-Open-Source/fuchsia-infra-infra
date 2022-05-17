// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"fmt"
	"strings"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/proto/git"
	"golang.org/x/exp/maps"
)

// suspectCommit represents a commit that is being considered as a potential
// culprit.
type suspectCommit struct {
	CommitInfo     *git.Commit                 `json:"-"`
	GerritChange   *buildbucketpb.GerritChange `json:"-"`
	CommitPosition int                         `json:"commit_position"`
	AffectedTest   bool                        `json:"affected_test"`
	// TODO(olivernewman): Only consider tags that appear in a small subset of
	// test names. Tags like "test" or "fuchsia" should not be considered.
	TagMatchesTest bool `json:"tag_matches_test"`
	// For each CI builder where the test is failing, the number of builds
	// containing this commit that passed before the first failed build.
	// If the first failure was *before* the commit landed, the value will be
	// negative.
	BlamelistDistances map[string]int `json:"blamelist_distances"`
}

func (c *suspectCommit) gerritURL() string {
	return fmt.Sprintf(
		"https://%s/c/%s/+/%d",
		c.GerritChange.Host,
		c.GerritChange.Project,
		c.GerritChange.Change,
	)
}

func (c *suspectCommit) commitSummary() string {
	return strings.Split(c.CommitInfo.Message, "\n")[0]
}

// score computes the 0-100 culprit score of the change, where a higher number
// means the commit is more likely to be the cause of the failure mode in
// question.
func (c *suspectCommit) score() int {
	var total, possible int
	for _, feature := range c.features() {
		if feature.Score < 0 || feature.Score > 100 {
			fmt.Printf("warning: score is out of range for change %s: %+v\n", c.gerritURL(), feature)
			if feature.Score < 0 {
				feature.Score = 0
			} else if feature.Score > 100 {
				feature.Score = 100
			}
		}
		// TODO: also take into account how rare it is for a suspect commit to
		// have a high score for this feature. We might want to lower the
		// weighting for features where many suspects are determined to have the
		// same score.
		total += feature.Score * feature.Weight
		possible += 100 * feature.Weight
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
			Name:   "blamelist distances",
			Score:  scoreBlamelistDistances(maps.Values(c.BlamelistDistances)),
			Weight: 4,
		},
		{
			Name:   "test affected by change",
			Score:  affectedScore,
			Weight: 3,
		},
		{
			Name:   "commit tag matches test name",
			Score:  tagMatchesScore,
			Weight: 1,
		},
	}
}
