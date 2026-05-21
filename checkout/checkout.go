// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.fuchsia.dev/infra/execution"
)

const gitFatalLogPrefix = "fatal: "

// Checkout checks out the git repo at repoURL according to the given build
// input.
//
// defaultRevision specifies the revision to check out if the build was
// triggered by a commit or change on a *different* repository, in which case we
// can't use the build input to determine which revision of `repoURL` to check
// out.
func Checkout(ctx context.Context, input *buildbucketpb.Build_Input, repoURL url.URL, defaultRevision, dir string) error {
	strat, err := newStrategy(input, repoURL, defaultRevision)
	if err != nil {
		return err
	}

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
