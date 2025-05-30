// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/proto/git"
)

func remote(name string) string {
	return "https://example.googlesource.com/" + name
}

func remoteURL(name string) *url.URL {
	u, err := url.Parse(remote(name))
	if err != nil {
		panic(err)
	}
	return u
}

type commit struct {
	hash string
	deps []string
}

func TestResolve(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		// commits is a list of commits (in chronological order, oldest first)
		// by repository remote.
		commits map[string][]commit
		repos   []repo
		want    []map[string][]string
	}{
		{
			name: "no-op",
			commits: map[string][]commit{
				remote("foo"): {
					commit{hash: "old"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("foo"),
					oldRev: "old",
					newRev: "old",
				},
			},
			want: nil,
		},
		{
			name: "one repo, one commit",
			commits: map[string][]commit{
				remote("foo"): {
					commit{hash: "old"},
					commit{hash: "abc"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("foo"),
					oldRev: "old",
					newRev: "abc",
				},
			},
			want: []map[string][]string{
				{remote("foo"): {"abc"}},
			},
		},
		{
			name: "one repo, multiple commits",
			commits: map[string][]commit{
				remote("foo"): {
					commit{hash: "old"},
					commit{hash: "012"},
					commit{hash: "123"},
					commit{hash: "234"},
					commit{hash: "345"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("foo"),
					oldRev: "old",
					newRev: "234",
				},
			},
			want: []map[string][]string{
				{remote("foo"): {"012"}},
				{remote("foo"): {"123"}},
				{remote("foo"): {"234"}},
			},
		},
		{
			name: "two repos",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123"},
					commit{hash: "234"},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd"},
					commit{hash: "cde"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("bar"),
					oldRev: "old1",
					newRev: "234",
				},
				{
					remote: remoteURL("foo"),
					oldRev: "old2",
					newRev: "cde",
				},
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
				{remote("bar"): {"123"}},
				{remote("bar"): {"234"}},
				{remote("foo"): {"abc"}},
				{remote("foo"): {"bcd"}},
				{remote("foo"): {"cde"}},
			},
		},
		{
			name: "two repos, one dep already rolled",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012", deps: []string{"older2"}},
				},
				remote("foo"): {
					commit{hash: "older2"},
					commit{hash: "old2"},
					commit{hash: "abc"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("bar"),
					oldRev: "old1",
					newRev: "012",
				},
				{
					remote: remoteURL("foo"),
					oldRev: "old2",
					newRev: "abc",
				},
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
				{remote("foo"): {"abc"}},
			},
		},
		{
			name: "circular deps",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"bcd"}},
					commit{hash: "234"},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{"123"}},
					commit{hash: "cde"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("bar"),
					oldRev: "old1",
					newRev: "234",
				},
				{
					remote: remoteURL("foo"),
					oldRev: "old2",
					newRev: "cde",
				},
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
				{remote("foo"): {"abc"}},
				{
					remote("bar"): {"123"},
					remote("foo"): {"bcd"},
				},
				{remote("bar"): {"234"}},
				{remote("foo"): {"cde"}},
			},
		},
		{
			// Crisscrossed circular dependencies
			//
			//  bar   foo
			//         O
			//         |
			//   O     O
			//   \ \ / |
			//   O  X  O
			//   | / \ |
			//   O     O
			//   |     |
			//   O
			//   |
			name: "crisscrossed circular deps",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"cde"}},
					commit{hash: "234"},
					commit{hash: "345", deps: []string{"abc"}},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc", deps: []string{"345"}},
					commit{hash: "bcd"},
					commit{hash: "cde", deps: []string{"123"}},
					commit{hash: "def"},
				},
			},
			repos: []repo{
				{
					remote: remoteURL("bar"),
					oldRev: "old1",
					newRev: "345",
				},
				{
					remote: remoteURL("foo"),
					oldRev: "old2",
					newRev: "def",
				},
			},
			want: []map[string][]string{
				{
					remote("bar"): {"012"},
				},
				{
					remote("bar"): {"123", "234", "345"},
					remote("foo"): {"abc", "bcd", "cde"},
				},
				{
					remote("foo"): {"def"},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotCommits, err := resolve(
				t.Context(),
				tc.repos,
				"main",
				&fakeGitilesClient{commits: tc.commits},
				&fakeGerritClient{commits: tc.commits})
			if err != nil {
				t.Fatal(err)
			}

			// Convert commit objects to just hashes for comparison with the
			// `want` data.
			got := make([]map[string][]string, len(gotCommits))
			for i, group := range gotCommits {
				got[i] = make(map[string][]string)
				for remote, commits := range group {
					for _, commit := range commits {
						got[i][remote] = append(got[i][remote], commit.Id)
					}
				}
			}

			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolve diff (-want +got):\n%s", diff)
			}
		})
	}
}

type fakeGitilesClient struct {
	commits map[string][]commit
}

func (g *fakeGitilesClient) Log(ctx context.Context, remote *url.URL, oldRev, newRev string) ([]*git.Commit, error) {
	for commitRemote, commits := range g.commits {
		if remote.String() != commitRemote {
			continue
		}

		startIndex := slices.IndexFunc(commits, func(commit commit) bool {
			return commit.hash == oldRev
		})
		if startIndex < 0 {
			return nil, fmt.Errorf("oldRev %s does not exist", oldRev)
		}

		endIndex := slices.IndexFunc(commits, func(commit commit) bool {
			return commit.hash == newRev
		})
		if endIndex < 0 {
			return nil, fmt.Errorf("newRev %s does not exist", newRev)
		}

		var log []*git.Commit
		for i := startIndex + 1; i <= endIndex; i++ {
			commit := commits[i]
			entry := &git.Commit{
				Id:      commit.hash,
				Message: "do something\n\nFooter: foo",
			}
			for _, dep := range commit.deps {
				entry.Message += "\nDepends-on: example:I" + dep
			}
			if i > 0 {
				entry.Parents = append(entry.Parents, commits[i-1].hash)
			}
			log = append(log, entry)
		}
		// Logs are in reverse chronological order.
		slices.Reverse(log)
		return log, nil
	}
	return nil, fmt.Errorf("no such remote %s", remote)
}

type fakeGerritClient struct {
	commits map[string][]commit
}

func (g *fakeGerritClient) SearchChanges(ctx context.Context, host string, query string) ([]*gerritpb.ChangeInfo, error) {
	var rev string
	for part := range strings.SplitSeq(query, " ") {
		// For simplicity, pretend that the change ID is always the change
		// revision with a leading "I".
		if strings.HasPrefix(part, "change:I") {
			rev = strings.TrimPrefix(part, "change:I")
			break
		}
	}
	if rev == "" {
		return nil, fmt.Errorf("fake gerrit client requires a `change:` query")
	}

	var res []*gerritpb.ChangeInfo
	for remote, commits := range g.commits {
		u, err := url.Parse(remote)
		if err != nil {
			return nil, err
		}
		if u.Host != strings.ReplaceAll(host, "-review", "") {
			continue
		}
		for _, commit := range commits {
			if commit.hash != rev {
				continue
			}
			msg := "do something\n\nFooter: foo"
			for _, dep := range commit.deps {
				msg += "\nDepends-on: example:I" + dep
			}
			res = append(res, &gerritpb.ChangeInfo{
				CurrentRevision: rev,
				Project:         strings.TrimPrefix(u.Path, "/"),
				Status:          gerritpb.ChangeStatus_MERGED,
				Revisions: map[string]*gerritpb.RevisionInfo{
					rev: {
						Commit: &gerritpb.CommitInfo{
							Message: msg,
						},
					},
				},
			})
		}
	}

	return res, nil
}
