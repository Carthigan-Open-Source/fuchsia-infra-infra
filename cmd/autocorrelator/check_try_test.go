// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.fuchsia.dev/infra/cmd/autocorrelator/findings"

	"github.com/google/go-cmp/cmp"
)

func TestCheckTry(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		builds          []*buildbucketpb.Build
		changeNum       int64
		status          buildbucketpb.Status
		summaryMarkdown string
		expected        []*findings.SummarySimilarity
	}{
		{
			builds: []*buildbucketpb.Build{
				{
					Id:              int64(999999),
					Status:          buildbucketpb.Status_SUCCESS,
					SummaryMarkdown: "",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(111111),
							},
						},
					},
				},
				{
					Id:              int64(999998),
					Status:          buildbucketpb.Status_FAILURE,
					SummaryMarkdown: "ERROR",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(222222),
							},
						},
					},
				},
				// This matches the input change number, and should be ignored.
				{
					Id:              int64(999998),
					Status:          buildbucketpb.Status_FAILURE,
					SummaryMarkdown: "ERROR",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(123456),
							},
						},
					},
				},
				// This does not match the input status of FAILURE, and should
				// be ignored.
				{
					Id:              int64(999997),
					Status:          buildbucketpb.Status_INFRA_FAILURE,
					SummaryMarkdown: "ERROR: checkout failed",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(333333),
							},
						},
					},
				},
			},
			status:          buildbucketpb.Status_FAILURE,
			changeNum:       int64(123456),
			summaryMarkdown: "ERROR",
			expected: []*findings.SummarySimilarity{
				{
					Score:   0.0,
					BuildId: "999999",
					IsGreen: true,
				},
				{
					Score:   1.0,
					BuildId: "999998",
					IsGreen: false,
				},
			},
		},
	}

	for _, test := range tests {
		comparator := mockComparator{}
		ss := checkTry(test.builds, test.changeNum, test.status, test.summaryMarkdown, comparator)
		if diff := cmp.Diff(test.expected, ss); diff != "" {
			t.Fatalf("different (-want +got):\n%s", diff)
		}
	}
}
