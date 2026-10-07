// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/logging"
	"go.fuchsia.dev/infra/execution"
)

const gitFatalLogPrefix = "fatal: "

// Options configures optional checkout behavior.
type Options struct {
	// ShallowRebase makes checkouts of a Gerrit change on top of a parent
	// commit fetch only the commits needed for the rebase, rather than the
	// full repository history. See checkoutChange.
	//
	// Callers must only set this if the change is open and is a single
	// non-merge commit whose parent is already merged.
	//
	// If the shallow checkout fails for any reason, including a merge
	// conflict, the checkout falls back to fetching the full history, so that
	// the result (and any reported conflict) matches a full checkout.
	ShallowRebase bool
}

// Checkout checks out the git repo at repoURL according to the given build
// input.
//
// defaultRevision specifies the revision to check out if the build was
// triggered by a commit or change on a *different* repository, in which case we
// can't use the build input to determine which revision of `repoURL` to check
// out.
func Checkout(ctx context.Context, input *buildbucketpb.Build_Input, repoURL url.URL, defaultRevision, dir string) error {
	return CheckoutWithOptions(ctx, input, repoURL, defaultRevision, dir, Options{})
}

// CheckoutWithOptions is like Checkout, but with additional options.
func CheckoutWithOptions(ctx context.Context, input *buildbucketpb.Build_Input, repoURL url.URL, defaultRevision, dir string, opts Options) error {
	strat, err := newStrategy(input, repoURL, defaultRevision)
	if err != nil {
		return err
	}

	if change, ok := strat.(checkoutChange); ok && opts.ShallowRebase && change.parent != nil {
		// Only this copy is shallow; strat is never shallow, so the fallback
		// below is always a full checkout.
		shallowStrat := change
		shallowStrat.shallow = true
		err := runStrategy(ctx, shallowStrat, repoURL, dir)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return err
		}
		if _, ok := errors.AsType[mergeConflictError](err); ok {
			// The shallow rebase can't see the repository history, so it
			// can hit conflicts that the full rebase wouldn't, e.g. if the
			// change's content is already upstream. Only report a conflict
			// if the full rebase hits it too.
			logging.Warningf(ctx, "Shallow rebase of %s hit a merge conflict, retrying with a full checkout to confirm", repoURL.String())
		} else {
			logging.Warningf(ctx, "Shallow checkout of %s failed, falling back to a full checkout: %s", repoURL.String(), err)
		}
		if err := clearDir(dir); err != nil {
			return fmt.Errorf("failed to clean up after shallow checkout: %w", err)
		}
	}
	return runStrategy(ctx, strat, repoURL, dir)
}

// runStrategy runs a single checkout strategy in dir.
func runStrategy(ctx context.Context, strat strategy, repoURL url.URL, dir string) error {
	logging.Infof(ctx, "Checking out %s using strategy %T (%s)", repoURL.String(), strat, strat)

	var outputBuf strings.Builder
	outputWriter := io.MultiWriter(os.Stderr, &outputBuf)
	// Write everything to stderr. luciexe expects the stdout of the
	// recipe_wrapper tool to be a proto.
	executor := execution.NewExecutor(outputWriter, outputWriter, dir)
	if err := strat.Checkout(ctx, executor); err != nil {
		return parseGitError(err, outputBuf.String())
	}
	return nil
}

// clearDir removes all contents of dir, leaving dir itself in place.
func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

type mergeConflictError struct {
	error
}

func (e mergeConflictError) IsInfraFailure() bool {
	return false
}

func parseGitError(err error, stderr string) error {
	if strings.Contains(stderr, "CONFLICT") {
		var conflictLines []string
		for line := range strings.SplitSeq(stderr, "\n") {
			if strings.Contains(line, "CONFLICT") {
				conflictLines = append(conflictLines, line)
			}
		}
		if len(conflictLines) > 0 {
			return mergeConflictError{error: fmt.Errorf("merge conflict during rebase:\n\n```\n%s\n```\n\nOriginal error: %w", strings.Join(conflictLines, "\n"), err)}
		}
	}

	// When git fails it usually emits a "fatal" log in the last line of stderr.
	// Make a best effort at parsing out that line and including it in the error
	// message.
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) > 0 {
		lastLine := lines[len(lines)-1]
		if after, ok := strings.CutPrefix(lastLine, gitFatalLogPrefix); ok {
			return fmt.Errorf("%s. Original error: %w", after, err)
		}
	}
	return err
}
