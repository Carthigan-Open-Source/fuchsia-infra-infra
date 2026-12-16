// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"google.golang.org/protobuf/proto"

	"go.fuchsia.dev/infra/execution"
)

// strategy checks out a git repository according to a Buildbucket build input.
type strategy interface {
	Checkout(ctx context.Context, e *execution.Executor) error
	Equal(other strategy) bool
}

// newStrategy selects a strategy for the given git repo URL and build input. input is the
// current Buildbucket build input. repoURL is the repository containing test inputs. This
// ensures that the patched versions of test inputs are used if they're modified, or
// fetched from an expected revision if not.
//
//	If the build input indicates that the repo at repoURL was modified:
//	  * checkout from patchset if the build input has a Gerrit change.
//	  * checkout from a commit if the build input has Gitiles commit.
//
//	If the build input indicates otherwise:
//	  * error if there is no Gitiles commit or Gerrit change, to avoid masking the bug
//	    that there is no build input (nothing to test).
//	  * otherwise checkout at defaultRevision, which can be either a ref (e.g.
//	    refs/heads/main) or a commit hash.
func newStrategy(input *buildbucketpb.Build_Input, repoURL url.URL, defaultRevision string) (strategy, error) {
	if len(input.GerritChanges) == 0 && input.GitilesCommit == nil {
		return nil, errors.New("build input has no changes")
	}

	if len(input.GerritChanges) > 0 {
		change := input.GerritChanges[0]
		changeURL := url.URL{
			Scheme: repoURL.Scheme, // gerrit changes have no scheme.
			Host:   RemoveCodeReviewSuffix(change.Host),
			Path:   change.Project,
		}
		if changeURL.String() == repoURL.String() {
			return checkoutChange{change: change, parent: input.GitilesCommit}, nil
		}
	} else if input.GitilesCommit != nil {
		commit := input.GitilesCommit
		commitURL := url.URL{
			Scheme: repoURL.Scheme, // gitiles commits have no scheme.
			Host:   commit.Host,
			Path:   commit.Project,
		}
		if commitURL.String() == repoURL.String() {
			return checkoutCommit{commit: input.GitilesCommit}, nil
		}
	}

	// The current build was not triggered by a change to the specified
	// repository, so we'll checkout at the default revision.
	commit := &buildbucketpb.GitilesCommit{
		Host:    repoURL.Host,
		Project: strings.TrimLeft(repoURL.Path, "/"),
		Id:      defaultRevision,
	}
	return checkoutCommit{commit}, nil
}

// checks out from a Gerrit change by rebasing that change on top of a Gitiles commit.
//
// If shallow is set, the rebase is done without fetching the repository's
// history. A rebase of a single commit is a 3-way merge that only needs three
// commits: the change itself, the change's parent (the merge base), and the
// commit being rebased onto. So rather than fetching the full history so that
// git can compute the merge base, we fetch exactly those three commits and
// tell git the merge base explicitly with `rebase --onto <base> HEAD~1`. For
// a single-commit change this produces the same result as a full rebase.
//
// A shallow rebase is only correct if the change is an open, single non-merge
// commit whose parent is already merged. If the change's content is already
// upstream, a full rebase would detect that and apply nothing, whereas a
// shallow rebase would re-apply it and likely conflict. In this case, a full
// checkout will then be applied (see CheckoutWithOptions).
type checkoutChange struct {
	change  *buildbucketpb.GerritChange
	parent  *buildbucketpb.GitilesCommit
	shallow bool
}

func (c checkoutChange) Equal(o strategy) bool {
	switch other := o.(type) {
	case checkoutChange:
		return other.shallow == c.shallow && proto.Equal(other.parent, c.parent) && proto.Equal(other.change, c.change)
	default:
		return false
	}
}

func (c checkoutChange) String() string {
	return fmt.Sprintf("change: %s parent: %s shallow: %t", c.change, c.parent, c.shallow)
}

func (c checkoutChange) Checkout(ctx context.Context, executor *execution.Executor) error {
	host := RemoveCodeReviewSuffix(c.change.Host)
	url := fmt.Sprintf("https://%s/%s", host, c.change.Project)
	ref := GitilesChangeRef(c.change)

	var changeFetch []string
	switch {
	case c.parent == nil:
		// If rebase is not necessary, we only need to fetch depth 1.
		changeFetch = []string{git, "fetch", "--quiet", "--depth=1", "origin", ref}
	case c.shallow:
		// Fetch the change and its parent commit, which is the merge base for
		// the rebase.
		changeFetch = []string{git, "fetch", "--quiet", "--no-tags", "--depth=2", "origin", ref}
	default:
		changeFetch = []string{git, "fetch", "--quiet", "--tags", "origin", ref}
	}

	cmds := []execution.Command{
		// Checkout the patch.
		{Args: []string{git, "init", "--quiet"}},
		{Args: []string{git, "remote", "add", "origin", url}},
		{Args: changeFetch},
		{Args: []string{git, "checkout", "--quiet", "--force", "FETCH_HEAD"}},
	}
	if c.parent == nil {
		return executor.ExecAll(ctx, cmds)
	}

	// Rebase on top of parent.
	parentFetch := []string{git, "fetch", "--quiet", "origin", c.parent.Id}
	rebase := []string{git, "rebase", "--quiet", "FETCH_HEAD"}
	if c.shallow {
		// Fetch only the commit to rebase onto, and replay only the change
		// commit (HEAD~1..HEAD) onto it.
		parentFetch = []string{git, "fetch", "--quiet", "--no-tags", "--depth=1", "origin", c.parent.Id}
		rebase = []string{git, "rebase", "--quiet", "--onto", "FETCH_HEAD", "HEAD~1"}
	}
	cmds = append(cmds,
		execution.Command{Args: parentFetch},
		// Rebase failures are generally user-caused, e.g. because the user
		// is trying to rebase a change that has a merge conflict with the
		// parent that needs to be manually fixed.
		execution.Command{Args: rebase, UserCausedError: true},
	)
	return executor.ExecAll(ctx, cmds)
}

// checks out from a Gitiles commit.
type checkoutCommit struct {
	commit *buildbucketpb.GitilesCommit
}

func (c checkoutCommit) String() string {
	return fmt.Sprintf("commit: %s", c.commit)
}

func (c checkoutCommit) Equal(o strategy) bool {
	switch other := o.(type) {
	case checkoutCommit:
		return proto.Equal(other.commit, c.commit)
	default:
		return false
	}
}

func (c checkoutCommit) Checkout(ctx context.Context, executor *execution.Executor) error {
	url := fmt.Sprintf("https://%s/%s", c.commit.Host, c.commit.Project)
	return executor.ExecAll(ctx, []execution.Command{
		{Args: []string{git, "init", "--quiet"}},
		{Args: []string{git, "remote", "add", "origin", url}},
		{Args: []string{git, "fetch", "--depth=1", "--quiet", "origin", c.commit.Id}},
		{Args: []string{git, "checkout", "--quiet", "FETCH_HEAD"}},
	})
}

// Converts foo-review.googlesource.com to foo.googlesource.com
func RemoveCodeReviewSuffix(host string) string {
	return strings.ReplaceAll(host, "-review.googlesource.com", ".googlesource.com")
}

// Returns the Gitiles ref for a gerrit changeNumber. The ref has the form xx/yyyy/zz
// where xx is `yyyy modulo 100` (always 2 digits), and zz is the patchset number.
func GitilesChangeRef(change *buildbucketpb.GerritChange) string {
	changeno := change.Change
	return fmt.Sprintf("refs/changes/%02d/%d/%d", changeno%100, changeno, change.Patchset)
}
