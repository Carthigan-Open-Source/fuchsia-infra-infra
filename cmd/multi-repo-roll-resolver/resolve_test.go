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
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/proto/git"
	"google.golang.org/protobuf/types/known/timestamppb"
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
	// open indicates that the commit corresponds to a CL that has not yet been
	// submitted.
	open bool
	// revertOf is the hash of the commit that this commit reverts, if any.
	revertOf string
}

// message returns a fake commit message for c.
func (c commit) message() string {
	msg := "do something\n\n"
	if c.revertOf != "" {
		msg += "This reverts commit " + c.revertOf + ".\n\n"
	}
	msg += "Footer: foo"
	for _, dep := range c.deps {
		msg += "\nDepends-on: example:I" + dep
	}
	return msg
}

// sha returns a fake 40-character commit hash, since revert detection only
// recognizes full hashes.
func sha(c byte) string {
	return strings.Repeat(string(c), 40)
}

// fakeCommitTime is the committer time that the fake Gitiles client reports
// for the commit at index i of a repo's commit list.
func fakeCommitTime(i int) time.Time {
	return time.Unix(int64(i)*3600, 0).UTC()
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
			gotCommits, gotBlockedErr, err := resolve(
				t.Context(),
				tc.repos,
				"main",
				fakeCommitTime(0),
				&fakeGitilesClient{commits: tc.commits},
				&fakeGerritClient{commits: tc.commits})
			if err != nil {
				t.Fatal(err)
			}
			if gotBlockedErr != "" {
				t.Errorf("unexpected blocked error: %s", gotBlockedErr)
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

// TestResolveMissingCommitInfo covers Gerrit omitting the current revision's
// commit info, which has happened right after a CL was submitted.
func TestResolveMissingCommitInfo(t *testing.T) {
	t.Parallel()

	repos := []repo{
		{remote: remoteURL("foo"), oldRev: "old1", newRev: "abc"},
		{remote: remoteURL("bar"), oldRev: "old2", newRev: "012"},
	}

	t.Run("merged dep falls back to gitiles", func(t *testing.T) {
		t.Parallel()
		commits := map[string][]commit{
			remote("foo"): {
				{hash: "old1"},
				{hash: "abc", deps: []string{"012"}},
			},
			remote("bar"): {
				{hash: "old2"},
				{hash: "012", deps: []string{"abc"}},
			},
		}
		got, _, err := resolve(
			t.Context(),
			repos,
			"main",
			fakeCommitTime(0),
			&fakeGitilesClient{commits: commits},
			&fakeGerritClient{commits: commits, omitCommitInfo: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got[0]) != 2 {
			t.Errorf("expected abc and 012 to roll together in one batch, got %v", got)
		}
	})

	t.Run("open dep fails", func(t *testing.T) {
		t.Parallel()
		commits := map[string][]commit{
			remote("foo"): {
				{hash: "old1"},
				{hash: "abc", deps: []string{"012"}},
			},
			remote("bar"): {
				{hash: "old2"},
				{hash: "012", deps: []string{"abc"}, open: true},
			},
		}
		_, _, err := resolve(
			t.Context(),
			[]repo{
				{remote: remoteURL("foo"), oldRev: "old1", newRev: "abc"},
				{remote: remoteURL("bar"), oldRev: "old2", newRev: "old2"},
			},
			"main",
			fakeCommitTime(0),
			&fakeGitilesClient{commits: commits},
			&fakeGerritClient{commits: commits, omitCommitInfo: true})
		if err == nil || !strings.Contains(err.Error(), "no commit message found") {
			t.Errorf("expected a missing commit message error, got %v", err)
		}
	})
}

func TestResolveBlocked(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		commits   map[string][]commit
		repos     []repo
		now       time.Time
		wantRolls []map[string][]string
		wantError string
	}{
		{
			// One side of a circular dependency landed recently, so it should
			// hold back the dependent commit without reporting an error yet.
			name: "circular dep with unsubmitted partner under threshold",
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
					commit{hash: "bcd", deps: []string{"123"}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "234"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now: fakeCommitTime(2).Add(10 * time.Minute),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "",
		},
		{
			// One side of a circular dependency landed over maxBlockedDuration
			// ago and its partner still hasn't landed.
			name: "circular dep with unsubmitted partner over threshold",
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
					commit{hash: "bcd", deps: []string{"123"}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "234"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded circular dependencies: " +
				"[foo/2](https://example-review.googlesource.com/c/foo/+/2). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			// The partner landed after the revision this build is rolling to,
			// so it will be picked up by a later build without human
			// intervention even if it's older than the threshold.
			name: "circular dep with partner merged after newRev",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "123", deps: []string{"bcd"}},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{"123"}},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now:       fakeCommitTime(1).Add(2 * time.Hour),
			wantRolls: nil,
			wantError: "",
		},
		{
			// Reverting the landed side of a stuck circular dependency should
			// unblock the roller. The reverted commit must roll in the same
			// batch as its revert so it's never pinned without its partner.
			name: "reverted circular dep with unsubmitted partner",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: sha('a'), deps: []string{"bcd"}},
					commit{hash: "234"},
					commit{hash: sha('b'), revertOf: sha('a')},
					commit{hash: "456"},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{sha('a')}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "456"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now: fakeCommitTime(5).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
				{remote("bar"): {sha('a'), "234", sha('b')}},
				{remote("bar"): {"456"}},
				{remote("foo"): {"abc"}},
			},
			wantError: "",
		},
		{
			// If the revert was itself reverted, the original commit is back
			// in effect so its dependencies still apply.
			name: "relanded circular dep with unsubmitted partner",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: sha('a'), deps: []string{"bcd"}},
					commit{hash: sha('b'), revertOf: sha('a')},
					commit{hash: sha('c'), revertOf: sha('b')},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{sha('a')}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: sha('c')},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now: fakeCommitTime(4).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded circular dependencies: " +
				"[foo/2](https://example-review.googlesource.com/c/foo/+/2). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			// The reverted commit's dependencies should stay ignored even if
			// it's reached via another commit's `Depends-on` footer.
			name: "reverted circular dep reached via another dependent",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: sha('a'), deps: []string{"bcd"}},
					commit{hash: sha('b'), revertOf: sha('a')},
				},
				remote("baz"): {
					commit{hash: "old3"},
					commit{hash: "def", deps: []string{sha('a')}},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{sha('a')}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: sha('b')},
				{remote: remoteURL("baz"), oldRev: "old3", newRev: "def"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {sha('a'), sha('b')}},
				{remote("foo"): {"abc"}},
				{remote("baz"): {"def"}},
			},
			wantError: "",
		},
		{
			// A blocked commit between the reverted commit and its revert
			// still blocks the batch containing both of them (and, as
			// always, every batch after it).
			name: "reverted commit with blocked commit before revert",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: sha('a'), deps: []string{"bcd"}},
					commit{hash: "234", deps: []string{"cde"}},
					commit{hash: sha('b'), revertOf: sha('a')},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "abc"},
					commit{hash: "bcd", deps: []string{sha('a')}, open: true},
					commit{hash: "cde", deps: []string{"234"}, open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: sha('b')},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "abc"},
			},
			now:       fakeCommitTime(2).Add(10 * time.Minute),
			wantRolls: nil,
			wantError: "",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCommits, gotError, err := resolve(
				t.Context(),
				tc.repos,
				"main",
				tc.now,
				&fakeGitilesClient{commits: tc.commits},
				&fakeGerritClient{commits: tc.commits})
			if err != nil {
				t.Fatal(err)
			}

			gotRolls := make([]map[string][]string, len(gotCommits))
			for i, group := range gotCommits {
				gotRolls[i] = make(map[string][]string)
				for remote, commits := range group {
					for _, commit := range commits {
						gotRolls[i][remote] = append(gotRolls[i][remote], commit.Id)
					}
				}
			}
			if diff := cmp.Diff(tc.wantRolls, gotRolls, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("resolve rolls diff (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantError, gotError); diff != "" {
				t.Errorf("resolve error diff (-want +got):\n%s", diff)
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
				Id:        commit.hash,
				Message:   commit.message(),
				Committer: &git.Commit_User{Time: timestamppb.New(fakeCommitTime(i))},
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
	// omitCommitInfo makes returned changes lack commit info for their
	// current revision.
	omitCommitInfo bool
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
		for i, commit := range commits {
			if commit.hash != rev {
				continue
			}
			status := gerritpb.ChangeStatus_MERGED
			if commit.open {
				status = gerritpb.ChangeStatus_NEW
			}
			msg := commit.message()
			change := &gerritpb.ChangeInfo{
				Number:          int64(i),
				CurrentRevision: rev,
				Project:         strings.TrimPrefix(u.Path, "/"),
				Status:          status,
			}
			if !g.omitCommitInfo {
				change.Revisions = map[string]*gerritpb.RevisionInfo{
					rev: {
						Commit: &gerritpb.CommitInfo{
							Message: msg,
						},
					},
				}
			}
			res = append(res, change)
		}
	}

	return res, nil
}
