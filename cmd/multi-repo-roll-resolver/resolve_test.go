// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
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
	// changeID overrides the default Change-Id ("I" + hash) in fakeGerritClient.
	changeID string
	branch   string
	deps     []string
	// open indicates that the commit corresponds to a CL that has not yet been
	// submitted.
	open bool
	// abandoned indicates that the commit corresponds to an abandoned CL.
	abandoned bool
	// revertOf is the hash of the commit that this commit reverts, if any.
	revertOf string
}

// fakeChangeID deterministically maps a short test identifier to a valid 40-hex
// Gerrit Change-Id so synthetic test hashes satisfy parseDepFooter.
func fakeChangeID(id string) string {
	if changeIDRegexp.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("I%x", sum[:20])
}

// message returns a fake commit message for c.
func (c commit) message() string {
	msg := "do something\n\n"
	if c.revertOf != "" {
		msg += "This reverts commit " + c.revertOf + ".\n\n"
	}
	msg += "Footer: foo"
	for _, dep := range c.deps {
		msg += "\nDepends-on: example:" + fakeChangeID(dep)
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
		branch  string
		dest    *destRepo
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
		{
			name: "dest repo dep already merged at dest rev",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012", deps: []string{"dest_head"}},
				},
				remote("dest"): {
					commit{hash: "dest_old"},
					commit{hash: "dest_head"},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "dest repo dep already merged before dest rev",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012", deps: []string{"dest_older"}},
				},
				remote("dest"): {
					commit{hash: "dest_older"},
					commit{hash: "dest_head"},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "abandoned duplicate change ID ignored in favor of merged change",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012", deps: []string{"shared"}},
				},
				remote("dest"): {
					commit{hash: "dest_old"},
					commit{hash: "dest_head", changeID: "shared"},
					commit{hash: "dest_abandoned", changeID: "shared", abandoned: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "change with same Change-Id on different branch of dest repo ignored",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012", deps: []string{"other_branch"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "other_branch", branch: "releases/f1", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
				branch: "main",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "change with same Change-Id on mismatched branch ignored client-side when dest branch differs",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1", branch: "upstream"},
					commit{hash: "012", branch: "upstream", deps: []string{"dest_wrong_branch", "rolled_wrong_branch"}},
				},
				remote("foo"): {
					commit{hash: "old2", branch: "upstream"},
					commit{hash: "rolled_wrong_branch", branch: "releases/f1", open: true},
				},
				remote("dest"): {
					commit{hash: "dest_head", branch: "releases/f1"},
					commit{hash: "dest_wrong_branch", branch: "upstream", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "old2"},
			},
			branch: "upstream",
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
				branch: "releases/f1",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "dest branch differs from source branch holds back open dest CL",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1", branch: "upstream"},
					commit{hash: "012", branch: "upstream"},
					commit{hash: "123", branch: "upstream", deps: []string{"dest_open"}},
				},
				remote("dest"): {
					commit{hash: "dest_head", branch: "releases/f1"},
					commit{hash: "dest_open", branch: "releases/f1", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			branch: "refs/heads/upstream",
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
				branch: "refs/heads/releases/f1",
			},
			want: []map[string][]string{
				{remote("bar"): {"012"}},
			},
		},
		{
			name: "regex source branch quoted cleanly with dest branch",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1", branch: `refs/tags/curl-\d+_\d+_0`},
					commit{hash: "012", branch: `refs/tags/curl-\d+_\d+_0`, deps: []string{"dest_open"}},
				},
				remote("dest"): {
					commit{hash: "dest_head", branch: "main"},
					commit{hash: "dest_open", branch: "main", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			branch: `refs/tags/curl-\d+_\d+_0`,
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
				branch: "main",
			},
			want: nil,
		},
		{
			name: "same repo different dest branch does not overwrite source oldRev",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1", branch: "upstream"},
					commit{hash: "012", branch: "upstream", deps: []string{"123"}},
					commit{hash: "123", branch: "upstream"},
					commit{hash: "dest_head", branch: "main"},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "012"},
			},
			branch: "upstream",
			dest: &destRepo{
				remote: remoteURL("bar"),
				rev:    "dest_head",
				branch: "main",
			},
			want: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			branch := tc.branch
			if branch == "" {
				branch = "main"
			}
			gotCommits, gotBlockedErr, err := resolve(
				t.Context(),
				tc.repos,
				branch,
				tc.dest,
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
			nil,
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
			nil,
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
		dest      *destRepo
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
				{remote("foo"): {"abc"}},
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
				{remote("foo"): {"abc"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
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
			now: fakeCommitTime(1).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("foo"): {"abc"}},
			},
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
				{remote("foo"): {"abc"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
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
			// still blocks the batch containing both of them (and any later
			// commits in the same repo), while unrelated repos can still roll.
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
			now: fakeCommitTime(2).Add(10 * time.Minute),
			wantRolls: []map[string][]string{
				{remote("foo"): {"abc"}},
			},
			wantError: "",
		},
		{
			name: "dest repo dep merged after dest rev (not yet ancestor)",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"dest_newer"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_newer"},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "",
		},
		{
			name: "dest repo dep open under threshold",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"dest_open"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_open", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(10 * time.Minute),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "",
		},
		{
			name: "dest repo dep open over threshold",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"dest_open"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_open", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
				"[dest/1](https://example-review.googlesource.com/c/dest/+/1). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			name: "dest repo dep abandoned over threshold",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "123", deps: []string{"dest_abandoned"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_abandoned", abandoned: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now:       fakeCommitTime(1).Add(2 * time.Hour),
			wantRolls: nil,
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
				"[dest/1](https://example-review.googlesource.com/c/dest/+/1). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			name: "multiple abandoned CLs with same Change-Id select newest deterministically",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"shared_abandoned"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_abandoned_1", changeID: "shared_abandoned", abandoned: true},
					commit{hash: "dest_abandoned_2", changeID: "shared_abandoned", abandoned: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "123"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"012"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
				"[dest/2](https://example-review.googlesource.com/c/dest/+/2). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			name: "reverted commit with open dest repo dep",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: sha('a'), deps: []string{"dest_open"}},
					commit{hash: sha('b'), revertOf: sha('a')},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_open", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: sha('b')},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {sha('a'), sha('b')}},
			},
			wantError: "",
		},
		{
			name: "unblocked commit before open dest repo dep rolls regardless of hash order",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "999"},
					commit{hash: "111", deps: []string{"000_dest"}},
					commit{hash: "222"},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "000_dest", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "222"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"999"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
				"[dest/1](https://example-review.googlesource.com/c/dest/+/1). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
		{
			name: "unblocked commit before post-dest-rev merged dep rolls regardless of hash order",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "999"},
					commit{hash: "111", deps: []string{"000_dest_newer"}},
					commit{hash: "222"},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "000_dest_newer"},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "222"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{remote("bar"): {"999"}},
			},
			wantError: "",
		},
		{
			name: "transitive dependent across repos held back while unrelated commits roll",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "999"},
					commit{hash: "111", deps: []string{"000_dest"}},
				},
				remote("foo"): {
					commit{hash: "old2"},
					commit{hash: "zzz"},
					commit{hash: "222", deps: []string{"111"}},
					commit{hash: "333"},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "000_dest", open: true},
				},
			},
			repos: []repo{
				{remote: remoteURL("bar"), oldRev: "old1", newRev: "111"},
				{remote: remoteURL("foo"), oldRev: "old2", newRev: "333"},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(10 * time.Minute),
			wantRolls: []map[string][]string{
				{remote("bar"): {"999"}},
				{remote("foo"): {"zzz"}},
			},
			wantError: "",
		},
		{
			name: "blocked error canonicalizes rawRemote links while preserving JSON output key",
			commits: map[string][]commit{
				remote("bar"): {
					commit{hash: "old1"},
					commit{hash: "012"},
					commit{hash: "123", deps: []string{"dest_open"}},
				},
				remote("dest"): {
					commit{hash: "dest_head"},
					commit{hash: "dest_open", open: true},
				},
			},
			repos: []repo{
				{
					remote:    remoteURL("bar"),
					rawRemote: "https://example.googlesource.com/a/bar.git/",
					oldRev:    "old1",
					newRev:    "123",
				},
			},
			dest: &destRepo{
				remote: remoteURL("dest"),
				rev:    "dest_head",
			},
			now: fakeCommitTime(2).Add(2 * time.Hour),
			wantRolls: []map[string][]string{
				{"https://example.googlesource.com/a/bar.git/": {"012"}},
			},
			wantError: "Rolls of [bar](https://example.googlesource.com/bar) have been blocked for over 30m " +
				"by unlanded dependencies: " +
				"[dest/1](https://example-review.googlesource.com/c/dest/+/1). " +
				"Land them, or if they can't land, revert the landed commits " +
				"that depend on them.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotCommits, gotError, err := resolve(
				t.Context(),
				tc.repos,
				"main",
				tc.dest,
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

var branchPredicateRE = regexp.MustCompile(`branch:("(?:\\.|[^"\\])*"|[^\s()]+)`)

func (g *fakeGerritClient) SearchChanges(ctx context.Context, host string, query string, _ ...gerritpb.QueryOption) ([]*gerritpb.ChangeInfo, error) {
	var wantChangeID string
	for part := range strings.SplitSeq(query, " ") {
		if strings.HasPrefix(part, "change:") {
			wantChangeID = strings.TrimPrefix(part, "change:")
			break
		}
	}
	if wantChangeID == "" {
		return nil, fmt.Errorf("fake gerrit client requires a `change:` query")
	}

	var allowedBranches []string
	for _, match := range branchPredicateRE.FindAllStringSubmatch(query, -1) {
		raw := match[1]
		if strings.HasPrefix(raw, `"`) {
			unquoted, err := strconv.Unquote(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid quoted branch predicate %s: %w", raw, err)
			}
			allowedBranches = append(allowedBranches, strings.TrimPrefix(unquoted, "refs/heads/"))
		} else {
			// Gerrit rejects unquoted backslashes in query values with HTTP 400.
			if strings.Contains(raw, `\`) {
				return nil, fmt.Errorf("unquoted backslash in Gerrit query %q", query)
			}
			allowedBranches = append(allowedBranches, strings.TrimPrefix(raw, "refs/heads/"))
		}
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
			changeID := commit.changeID
			if changeID == "" {
				changeID = commit.hash
			}
			if fakeChangeID(changeID) != wantChangeID {
				continue
			}
			commitBranch := commit.branch
			if commitBranch == "" {
				commitBranch = "main"
			}
			commitBranch = strings.TrimPrefix(commitBranch, "refs/heads/")
			if len(allowedBranches) > 0 && !slices.Contains(allowedBranches, commitBranch) {
				continue
			}
			status := gerritpb.ChangeStatus_MERGED
			if commit.open {
				status = gerritpb.ChangeStatus_NEW
			} else if commit.abandoned {
				status = gerritpb.ChangeStatus_ABANDONED
			}
			msg := commit.message()
			change := &gerritpb.ChangeInfo{
				Number:          int64(i),
				CurrentRevision: commit.hash,
				Project:         strings.Trim(u.Path, "/"),
				Branch:          commitBranch,
				Status:          status,
			}
			if !g.omitCommitInfo {
				change.Revisions = map[string]*gerritpb.RevisionInfo{
					commit.hash: {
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

type recordedQuery struct {
	host  string
	query string
	opts  []gerritpb.QueryOption
}

type mapGerritClient struct {
	byQuery  map[string][]*gerritpb.ChangeInfo
	queries  []string
	recorded []recordedQuery
}

func (c *mapGerritClient) SearchChanges(_ context.Context, host, query string, opts ...gerritpb.QueryOption) ([]*gerritpb.ChangeInfo, error) {
	key := host + "|" + query
	c.queries = append(c.queries, key)
	c.recorded = append(c.recorded, recordedQuery{
		host:  host,
		query: query,
		opts:  slices.Clone(opts),
	})
	res, ok := c.byQuery[key]
	if !ok {
		return nil, nil
	}
	return slices.Clone(res), nil
}

type staticGitilesClient struct {
	log []*git.Commit
}

func (c *staticGitilesClient) Log(_ context.Context, _ *url.URL, _, _ string) ([]*git.Commit, error) {
	return slices.Clone(c.log), nil
}

func TestParseDepFooter(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		dep      string
		wantHost string
		wantID   string
		wantOK   bool
	}{
		{
			name:     "bare Change-Id uses default host",
			dep:      "Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantHost: "fuchsia.googlesource.com",
			wantID:   "Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantOK:   true,
		},
		{
			name:     "valid host prefix lowercased",
			dep:      "Other-Host:Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantHost: "other-host.googlesource.com",
			wantID:   "Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantOK:   true,
		},
		{
			name:   "rejects SSRF query injection in host",
			dep:    "a.evil.com?:Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantOK: false,
		},
		{
			name:   "rejects host with dot",
			dep:    "foo.bar:Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantOK: false,
		},
		{
			name:   "rejects URL instead of host:change-id",
			dep:    "https://evil.example/foo",
			wantOK: false,
		},
		{
			name:   "rejects multiple colons",
			dep:    "fuchsia:extra:Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			wantOK: false,
		},
		{
			name:   "rejects query operator injection in change ID",
			dep:    "I1234 OR I5678",
			wantOK: false,
		},
		{
			name:   "rejects empty ID",
			dep:    "fuchsia:   ",
			wantOK: false,
		},
		{
			name:   "rejects numeric CL number",
			dep:    "12345",
			wantOK: false,
		},
		{
			name:   "rejects host-qualified numeric CL number",
			dep:    "fuchsia:12345",
			wantOK: false,
		},
		{
			name:   "rejects short Change-Id prefix",
			dep:    "I1234",
			wantOK: false,
		},
		{
			name:   "rejects non-Change-Id token",
			dep:    "none",
			wantOK: false,
		},
		{
			name:   "rejects uppercase hex in Change-Id",
			dep:    "I" + strings.Repeat("A", 40),
			wantOK: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotHost, gotID, gotOK := parseDepFooter(tc.dep, "fuchsia.googlesource.com")
			if gotOK != tc.wantOK || gotHost != tc.wantHost || gotID != tc.wantID {
				t.Errorf("parseDepFooter(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.dep, gotHost, gotID, gotOK, tc.wantHost, tc.wantID, tc.wantOK)
			}
		})
	}
}

func TestPopulateGraphSkipsUnrolledAndMalformedDeps(t *testing.T) {
	t.Parallel()

	gitiles := &staticGitilesClient{
		log: []*git.Commit{
			{
				Id: "abc",
				Message: strings.Join([]string{
					"[foo] Commit with external and malformed Depends-on footers",
					"",
					"Depends-on: other-host:Icccccccccccccccccccccccccccccccccccccccc",
					"Depends-on: a.evil.com?:Idddddddddddddddddddddddddddddddddddddddd",
					"Depends-on: https://evil.example/foo",
					"Depends-on: I1234 OR I5678",
					"Depends-on: none",
					"Depends-on: 12345",
					"Depends-on: I1234",
				}, "\n"),
			},
		},
	}
	gerrit := &mapGerritClient{}
	gotOut, gotBlockedErr, err := resolve(
		t.Context(),
		[]repo{{remote: remoteURL("foo"), oldRev: "old", newRev: "abc"}},
		"main",
		&destRepo{remote: remoteURL("integration"), rev: "dest1"},
		fakeCommitTime(0),
		gitiles,
		gerrit,
	)
	if err != nil {
		t.Fatalf("resolve() unexpected error: %v", err)
	}
	if gotBlockedErr != "" {
		t.Errorf("resolve() unexpected blockedErr: %q", gotBlockedErr)
	}
	if len(gerrit.queries) != 0 {
		t.Errorf("expected zero Gerrit queries, got %v", gerrit.queries)
	}
	if len(gotOut) != 1 || len(gotOut[0][remote("foo")]) != 1 || gotOut[0][remote("foo")][0].GetId() != "abc" {
		t.Errorf("unexpected roll output: %v", gotOut)
	}
}

func TestPopulateGraphAvoidsDuplicateCycleQueries(t *testing.T) {
	t.Parallel()

	const (
		parentID = "Iaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		childID  = "Ibbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	gitiles := &staticGitilesClient{
		log: []*git.Commit{
			{
				Id:      "child_rev",
				Message: "[foo] Child\n\nDepends-on: " + parentID + "\nChange-Id: " + childID,
			},
		},
	}
	parentQ := `example-review.googlesource.com|change:` + parentID + ` branch:"main"`
	childQ := `example-review.googlesource.com|change:` + childID + ` branch:"main"`
	gerrit := &mapGerritClient{
		byQuery: map[string][]*gerritpb.ChangeInfo{
			parentQ: {{
				Number:          1001,
				Project:         "integration",
				Branch:          "main",
				Status:          gerritpb.ChangeStatus_NEW,
				CurrentRevision: "parent_rev",
				Revisions: map[string]*gerritpb.RevisionInfo{
					"parent_rev": {Commit: &gerritpb.CommitInfo{Message: "[integration] Parent\n\nDepends-on: " + childID}},
				},
			}},
			childQ: {{
				Number:          2002,
				Project:         "foo",
				Branch:          "main",
				Status:          gerritpb.ChangeStatus_MERGED,
				CurrentRevision: "child_rev",
				Revisions: map[string]*gerritpb.RevisionInfo{
					"child_rev": {Commit: &gerritpb.CommitInfo{Message: "[foo] Child\n\nDepends-on: " + parentID}},
				},
			}},
		},
	}

	gotOut, _, err := resolve(
		t.Context(),
		[]repo{{remote: remoteURL("foo"), oldRev: "old", newRev: "child_rev"}},
		"main",
		&destRepo{remote: remoteURL("integration"), rev: "dest1"},
		fakeCommitTime(0),
		gitiles,
		gerrit,
	)
	if err != nil {
		t.Fatalf("resolve() unexpected error: %v", err)
	}
	if len(gotOut) != 0 {
		t.Errorf("expected empty roll output for blocked cycle, got %v", gotOut)
	}
	wantQueries := []string{parentQ, childQ}
	if diff := cmp.Diff(wantQueries, gerrit.queries); diff != "" {
		t.Errorf("Gerrit queries diff (-want +got):\n%s", diff)
	}
}
