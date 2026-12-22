// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/texttheater/golang-levenshtein/levenshtein"
	"go.chromium.org/luci/auth"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"go.fuchsia.dev/infra/cmd/autocorrelator/compare"
	"go.fuchsia.dev/infra/cmd/autocorrelator/findings"
	"go.fuchsia.dev/infra/cmd/autocorrelator/scrub"
)

func TestCheckTry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name               string
		builds             []*buildbucketpb.Build
		changeNum          int64
		status             buildbucketpb.Status
		summaryMarkdown    string
		ignoreSkippedBuild bool
		ignoreSkippedTests bool
		ignoreFailedBuild  bool
		expected           []*findings.SummarySimilarity
	}{
		{
			name: "many past builds",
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
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{},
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
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{},
						},
					},
				},
				// This has an unaffected build graph, and should be ignored.
				{
					Id:              int64(999997),
					Status:          buildbucketpb.Status_SUCCESS,
					SummaryMarkdown: "",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(222222),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{
								"skipped_because_unaffected": {
									Kind: &structpb.Value_BoolValue{
										BoolValue: true,
									},
								},
							},
						},
					},
				},
				// This has no affected tests, and should be ignored.
				{
					Id:              int64(999996),
					Status:          buildbucketpb.Status_SUCCESS,
					SummaryMarkdown: "",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(222222),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{
								"affected_tests_no_work": {
									Kind: &structpb.Value_BoolValue{
										BoolValue: true,
									},
								},
							},
						},
					},
				},
				// This failed to build, and should be ignored.
				{
					Id:              int64(999995),
					Status:          buildbucketpb.Status_SUCCESS,
					SummaryMarkdown: "",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(222222),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{
								"failed_to_build": {
									Kind: &structpb.Value_BoolValue{
										BoolValue: true,
									},
								},
							},
						},
					},
				},
				// This matches the input change number, and should be ignored.
				{
					Id:              int64(999994),
					Status:          buildbucketpb.Status_FAILURE,
					SummaryMarkdown: "ERROR",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(123456),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{},
						},
					},
				},
				// This does not match the input status of FAILURE, and should
				// be ignored.
				{
					Id:              int64(999993),
					Status:          buildbucketpb.Status_INFRA_FAILURE,
					SummaryMarkdown: "ERROR: checkout failed",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(333333),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{},
						},
					},
				},
				// This has no output properties and should be ignored.
				{
					Id:              int64(999992),
					Status:          buildbucketpb.Status_FAILURE,
					SummaryMarkdown: "failed for unknown reasons",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(333333),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{
						Properties: nil,
					},
				},
				// This is a CANCELED build which should be ignored.
				{
					Id:              int64(999991),
					Status:          buildbucketpb.Status_CANCELED,
					SummaryMarkdown: "canceled",
					Input: &buildbucketpb.Build_Input{
						GerritChanges: []*buildbucketpb.GerritChange{
							{
								Change: int64(333333),
							},
						},
					},
					Output: &buildbucketpb.Build_Output{},
				},
			},
			status:             buildbucketpb.Status_FAILURE,
			changeNum:          int64(123456),
			summaryMarkdown:    "ERROR",
			ignoreSkippedBuild: true,
			ignoreSkippedTests: true,
			ignoreFailedBuild:  true,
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
		{
			name: "past build with no gerrit_changes",
			builds: []*buildbucketpb.Build{
				{
					Id:              int64(999999),
					Status:          buildbucketpb.Status_SUCCESS,
					SummaryMarkdown: "",
					Input:           &buildbucketpb.Build_Input{},
					Output: &buildbucketpb.Build_Output{
						Properties: &structpb.Struct{
							Fields: map[string]*structpb.Value{},
						},
					},
				},
			},
			status:             buildbucketpb.Status_FAILURE,
			changeNum:          int64(123456),
			summaryMarkdown:    "ERROR",
			ignoreSkippedBuild: true,
			ignoreSkippedTests: true,
			ignoreFailedBuild:  true,
			expected:           nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			comparator := mockComparator{}
			ss := checkTry(test.builds, test.changeNum, test.status, test.summaryMarkdown, comparator, test.ignoreSkippedBuild, test.ignoreSkippedTests, test.ignoreFailedBuild, scrub.Options{})
			if diff := cmp.Diff(test.expected, ss); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckTryScrubbing(t *testing.T) {
	t.Parallel()

	orig := "````\nFAILED: obj/foo/bar.o\nerror: undefined symbol: baz\n````\n\nYou can reproduce this build by running `fx repro 123456`"
	different := "````\nFAILED: obj/other/qux.o\nerror: syntax error in completely unrelated target\n````\n\nYou can reproduce this build by running `fx repro 999999`"

	makeBuild := func(id int64, change int64, summary string) *buildbucketpb.Build {
		return &buildbucketpb.Build{
			Id:              id,
			Status:          buildbucketpb.Status_FAILURE,
			SummaryMarkdown: summary,
			Input: &buildbucketpb.Build_Input{
				GerritChanges: []*buildbucketpb.GerritChange{{Change: change}},
			},
			Output: &buildbucketpb.Build_Output{
				Properties: &structpb.Struct{Fields: map[string]*structpb.Value{}},
			},
		}
	}

	legacyAnnotated := "This failure may be a false rejection.\n\n" +
		"Similar failures found in try: 0.98 avg similarity in 3 builds\n\n" +
		"- https://cr-buildbucket.appspot.com/build/111\n" +
		"- https://cr-buildbucket.appspot.com/build/222\n" +
		"- https://cr-buildbucket.appspot.com/build/333\n\n" +
		"Original failure continues below.\n\n" +
		orig

	newAnnotated := "This failure may be a false rejection (3 similar failures; see links below).\n\n" +
		orig + "\n\n" +
		"Correlated failures:\n\n" +
		"Similar failures found in try: 0.98 avg similarity in 3 builds\n\n" +
		"- https://cr-buildbucket.appspot.com/build/111\n" +
		"- https://cr-buildbucket.appspot.com/build/222\n" +
		"- https://cr-buildbucket.appspot.com/build/333"

	newAnnotatedTruncated := newAnnotated + "\n\nSee full failure message in step details."

	opts := scrub.Options{
		Header:       "This failure may be a false rejection.",
		Footer:       "Original failure continues below.",
		BannerPrefix: "This failure may be a false rejection",
		SuffixHeader: "Correlated failures:",
	}

	builds := []*buildbucketpb.Build{
		makeBuild(1, 200001, legacyAnnotated),
		makeBuild(2, 200002, newAnnotated),
		makeBuild(3, 200003, newAnnotatedTruncated),
		makeBuild(4, 200004, different),
	}

	comparator := compare.LevenshteinComparator{Opts: levenshtein.DefaultOptions}
	got := checkTry(builds, 100000, buildbucketpb.Status_FAILURE, orig, comparator, false, false, false, opts)
	if len(got) != 4 {
		t.Fatalf("expected 4 findings, got %d", len(got))
	}
	if got[0].Score < 0.99 {
		t.Errorf("legacy annotated build score = %f, want >= 0.99", got[0].Score)
	}
	if got[1].Score != 1.0 {
		t.Errorf("new annotated build score = %f, want 1.0", got[1].Score)
	}
	if got[2].Score != 1.0 {
		t.Errorf("truncated new annotated build score = %f, want 1.0", got[2].Score)
	}
	if got[3].Score >= 0.8 {
		t.Errorf("unrelated build score = %f, want < 0.8", got[3].Score)
	}
}

func TestCheckTryParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{
			name: "legacy header and footer",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
				"-scrub-header", "This failure may be a false rejection.",
				"-scrub-footer", "Original failure continues below.",
			},
			wantErr: false,
		},
		{
			name: "new banner prefix and suffix header only",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
				"-scrub-banner-prefix", "This failure may be a false rejection",
				"-scrub-suffix-header", "Correlated failures:",
			},
			wantErr: false,
		},
		{
			name: "all four transition flags",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
				"-scrub-header", "This failure may be a false rejection.",
				"-scrub-footer", "Original failure continues below.",
				"-scrub-banner-prefix", "This failure may be a false rejection",
				"-scrub-suffix-header", "Correlated failures:",
			},
			wantErr: false,
		},
		{
			name: "header without footer fails",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
				"-scrub-header", "HEADER",
			},
			wantErr: true,
		},
		{
			name: "footer without header fails",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
				"-scrub-footer", "FOOTER",
			},
			wantErr: true,
		},
		{
			name: "no scrub flags fails",
			args: []string{
				"-builder", "fuchsia/try/builder",
				"-change-num", "12345",
				"-summary-markdown-path", "/tmp/summary.md",
			},
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := &checkTryRun{}
			c.Init(auth.Options{})
			if err := c.Flags.Parse(test.args); err != nil {
				t.Fatalf("Flags.Parse(%v) unexpected error: %s", test.args, err)
			}
			err := c.Parse()
			if (err != nil) != test.wantErr {
				t.Fatalf("Parse() error = %v, wantErr = %v", err, test.wantErr)
			}
		})
	}
}
