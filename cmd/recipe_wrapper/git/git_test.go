// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package git

import (
	"context"
	"errors"
	"net/url"
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestChooseRef(t *testing.T) {
	tests := []struct {
		name  string
		ref   string
		props map[string]any
		want  string
	}{
		{
			name: "no ref set",
			ref:  "",
			want: FallbackRef,
		},
		{
			name: "ref from commit",
			ref:  "refs/heads/foo",
			want: "refs/heads/foo",
		},
		{
			name: "ref overridden",
			ref:  "refs/heads/overridden",
			props: map[string]any{
				"recipes_integration_ref_override": "refs/heads/foo",
			},
			want: "refs/heads/foo",
		},
		{
			name: "mapped ref",
			ref:  "refs/heads/original",
			props: map[string]any{
				"recipes_integration_ref_mapping": map[string]any{
					"refs/heads/original": "refs/heads/mapped",
				},
			},
			want: "refs/heads/mapped",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			props, err := structpb.NewStruct(tc.props)
			if err != nil {
				t.Fatal(err)
			}
			build := &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties:    props,
					GitilesCommit: &buildbucketpb.GitilesCommit{Ref: tc.ref},
				},
			}
			got, err := chooseRef(build)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != got {
				t.Errorf("Expected ref %q, got %q", tc.want, got)
			}
		})
	}
}

func TestCanShallowRebase(t *testing.T) {
	change := &buildbucketpb.GerritChange{Change: 100, Patchset: 2}

	// changeInfo returns a ChangeInfo where patchset 2's commit has the given
	// parents (patchset 1 is an older, unrelated revision).
	changeInfo := func(parents ...string) *gerritpb.ChangeInfo {
		var ps []*gerritpb.CommitInfo_Parent
		for _, p := range parents {
			ps = append(ps, &gerritpb.CommitInfo_Parent{Id: p})
		}
		return &gerritpb.ChangeInfo{
			Status: gerritpb.ChangeStatus_NEW,
			Revisions: map[string]*gerritpb.RevisionInfo{
				"ps1": {Number: 1, Commit: &gerritpb.CommitInfo{Id: "ps1", Parents: []*gerritpb.CommitInfo_Parent{{Id: "old"}}}},
				"ps2": {Number: 2, Commit: &gerritpb.CommitInfo{Id: "ps2", Parents: ps}},
			},
		}
	}
	related := func(number int64, commit string, status gerritpb.ChangeStatus) *gerritpb.GetRelatedChangesResponse_ChangeAndCommit {
		return &gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
			Number:   number,
			Patchset: 1,
			Status:   status,
			Commit:   &gerritpb.CommitInfo{Id: commit},
		}
	}

	tests := []struct {
		name    string
		info    *gerritpb.ChangeInfo
		related []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit
		want    bool
	}{
		{
			name: "single commit with no related changes",
			info: changeInfo("base"),
			want: true,
		},
		{
			name: "parent is a merged change",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(99, "base", gerritpb.ChangeStatus_MERGED),
			},
			want: true,
		},
		{
			name: "only descendants are open",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(101, "child", gerritpb.ChangeStatus_NEW),
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
			},
			want: true,
		},
		{
			name: "stacked on an open change",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(99, "base", gerritpb.ChangeStatus_NEW),
			},
			want: false,
		},
		{
			name: "change is merged",
			info: func() *gerritpb.ChangeInfo {
				i := changeInfo("base")
				i.Status = gerritpb.ChangeStatus_MERGED
				return i
			}(),
			want: false,
		},
		{
			name: "change is abandoned",
			info: func() *gerritpb.ChangeInfo {
				i := changeInfo("base")
				i.Status = gerritpb.ChangeStatus_ABANDONED
				return i
			}(),
			want: false,
		},
		{
			name: "merge commit",
			info: changeInfo("base", "other"),
			want: false,
		},
		{
			name: "patchset not found",
			info: &gerritpb.ChangeInfo{},
			want: false,
		},
		{
			name: "parent merged but grandparent open",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(99, "base", gerritpb.ChangeStatus_MERGED),
				related(98, "grandparent", gerritpb.ChangeStatus_NEW),
			},
			want: false,
		},
		{
			name: "stacked on an abandoned change",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(99, "base", gerritpb.ChangeStatus_ABANDONED),
			},
			want: false,
		},
		{
			// The parent is an outdated patchset of a change that has since
			// merged. Only this change's own diff should be applied, which
			// matches what Gerrit does on submit, so this is safe.
			name: "parent is an outdated patchset of a merged change",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(99, "merged-patchset", gerritpb.ChangeStatus_MERGED),
			},
			want: true,
		},
		{
			name: "change missing from relation chain",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(99, "base", gerritpb.ChangeStatus_MERGED),
			},
			want: false,
		},
		{
			name: "stacked on an unmerged ancestor with no change number",
			info: changeInfo("base"),
			related: []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit{
				related(100, "ps2", gerritpb.ChangeStatus_NEW),
				related(0, "unmerged-base", gerritpb.ChangeStatus_CHANGE_STATUS_INVALID),
			},
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := canShallowRebase(change, tc.info, tc.related)
			if got != tc.want {
				t.Errorf("canShallowRebase() = %t (%s), want %t", got, reason, tc.want)
			}
		})
	}
}

func TestIntegrationCheckoutOptions(t *testing.T) {
	integrationURL, err := url.Parse(defaultIntegrationRemote)
	if err != nil {
		t.Fatal(err)
	}
	integrationChange := &buildbucketpb.GerritChange{
		Host:     "fuchsia-review.googlesource.com",
		Project:  "integration",
		Change:   1234,
		Patchset: 1,
	}
	baseCommit := &buildbucketpb.GitilesCommit{
		Host:    "fuchsia.googlesource.com",
		Project: "integration",
		Id:      "base-sha",
	}

	// check is the result of the stubbed Gerrit check; nil means it must not
	// be called.
	type checkResult struct {
		safe bool
		err  error
	}
	tests := []struct {
		name    string
		props   map[string]any
		changes []*buildbucketpb.GerritChange
		commit  *buildbucketpb.GitilesCommit
		check   *checkResult
		want    bool
	}{
		{
			name:    "disabled by property",
			props:   map[string]any{disableShallowCheckoutProperty: true},
			changes: []*buildbucketpb.GerritChange{integrationChange},
			commit:  baseCommit,
		},
		{
			name: "no integration change",
			changes: []*buildbucketpb.GerritChange{{
				Host:     "fuchsia-review.googlesource.com",
				Project:  "other-project",
				Change:   1234,
				Patchset: 1,
			}},
			commit: baseCommit,
		},
		{
			name:    "no base commit",
			changes: []*buildbucketpb.GerritChange{integrationChange},
		},
		{
			name:    "safe",
			changes: []*buildbucketpb.GerritChange{integrationChange},
			commit:  baseCommit,
			check:   &checkResult{safe: true},
			want:    true,
		},
		{
			name:    "not safe",
			changes: []*buildbucketpb.GerritChange{integrationChange},
			commit:  baseCommit,
			check:   &checkResult{safe: false},
		},
		{
			name:    "gerrit error",
			changes: []*buildbucketpb.GerritChange{integrationChange},
			commit:  baseCommit,
			check:   &checkResult{safe: true, err: errors.New("gerrit is down")},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			orig := isShallowRebaseSafeFn
			t.Cleanup(func() { isShallowRebaseSafeFn = orig })
			isShallowRebaseSafeFn = func(context.Context, *buildbucketpb.GerritChange) (bool, string, error) {
				if tc.check == nil {
					t.Fatal("unexpected Gerrit check")
				}
				return tc.check.safe, "stubbed", tc.check.err
			}
			props, err := structpb.NewStruct(tc.props)
			if err != nil {
				t.Fatal(err)
			}
			build := &buildbucketpb.Build{
				Input: &buildbucketpb.Build_Input{
					Properties:    props,
					GerritChanges: tc.changes,
					GitilesCommit: tc.commit,
				},
			}

			opts := integrationCheckoutOptions(t.Context(), build, integrationURL)
			if opts.ShallowRebase != tc.want {
				t.Errorf("integrationCheckoutOptions() = %+v, want ShallowRebase=%t", opts, tc.want)
			}
		})
	}
}
