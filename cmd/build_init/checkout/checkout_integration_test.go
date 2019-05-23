// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// This file implements integration tests for the checkout package. It depends on a real
// gitiles project (fuchsia.googlesource.com/infra/testproject) with real Gerrit
// patchsets. These tests are skipped on CQ. since they are integration tests. You can run
// them locally by invoking `go test` without the -short flag.
package checkout

import (
	"bytes"
	"io/ioutil"
	"net/url"
	"os"
	"strings"
	"testing"

	"fuchsia.googlesource.com/infra/infra/cmd/build_init/execution"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

// An integration test helper that encapsulates setup and teardown. It ensures that tests
// are run in isolated directories. Always `defer teardown` to ensure teardown even if the
// current go-routine panics.
//
// Example:
//
//  func TestFoo(t *testing.T) {
//    tb := testbed{t: t}
//    tb.setup()
//    defer tb.teardown()
//    ... test code ...
//  }
//
type testbed struct {
	t   *testing.T
	dir string
}

func (tb *testbed) setup() {
	if testing.Short() {
		tb.t.Skip("skipping integration tests when -test.short is set")
	}
	tmpdir, err := ioutil.TempDir("", "")
	if err != nil {
		tb.t.Fatal(err)
	}
	if err := os.Chdir(tmpdir); err != nil {
		tb.t.Fatal(err)
	}
	tb.dir = tmpdir
}

func (tb *testbed) teardown() {
	if err := os.RemoveAll(tb.dir); err != nil {
		tb.t.Fatal(err)
	}
}

// Verifies that a repository is checked out via rebasing a patchset onto a commit when
// the build input contains a Gerrit change and Gitiles commit for the input repository.
// We always fail if there's a merge conflict when attempting to rebase, so this test only
// verifies the case where there is no conflict.
func TestCheckoutChange(t *testing.T) {
	tb := testbed{t: t}
	tb.setup()
	defer tb.teardown()

	repo := url.URL{
		Scheme: "https",
		Host:   "fuchsia.googlesource.com",
		Path:   "infra/testproject",
	}
	input := buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{
			Host:    "fuchsia.googlesource.com",
			Project: "infra/testproject",
			Id:      "813624618670bf1ae072a5e24d05b0bbda7240a0",
		},
		GerritChanges: []*buildbucketpb.GerritChange{{
			Host:     "fuchsia-review.googlesource.com",
			Project:  "infra/testproject",
			Change:   284673,
			Patchset: 3,
		}},
	}
	if err := Checkout(input, repo); err != nil {
		t.Fatal("checkout failed", err)
	}

	var stdout, stderr bytes.Buffer
	executor := execution.NewExecutor(&stdout, &stderr)
	// Use the path to git loaded in the checkout package's init() function.
	if err := executor.Exec(git, "log", "--pretty=oneline", "--abbrev-commit"); err != nil {
		t.Fatal(err, stderr.String())
	}
	t.Log(stdout.String())
	t.Log(stderr.String())

	actualLog := strings.TrimSpace(stdout.String())
	expectedLog := "28d5d51 Add rebased.txt\n8136246 Add README.md"
	if actualLog != expectedLog {
		t.Errorf("expected commit log:\n%v\ngot:\n%v", expectedLog, actualLog)
	}
}

// Verifies that a repository is checked out from a commit when the build input contains a
// Gitiles commit for the input repository.
func TestCheckoutCommit(t *testing.T) {
	tb := testbed{t: t}
	tb.setup()
	defer tb.teardown()

	repo := url.URL{
		Scheme: "https",
		Host:   "fuchsia.googlesource.com",
		Path:   "infra/testproject",
	}
	input := buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{
			Host:    "fuchsia.googlesource.com",
			Project: "infra/testproject",
			Id:      "813624618670bf1ae072a5e24d05b0bbda7240a0",
		},
	}
	if err := Checkout(input, repo); err != nil {
		t.Fatal("checkout failed", err)
	}

	var stdout, stderr bytes.Buffer
	executor := execution.NewExecutor(&stdout, &stderr)
	// Use the path to git loaded in the checkout package's init() function.
	if err := executor.Exec(git, "log", "--pretty=oneline", "--abbrev-commit"); err != nil {
		t.Fatal(err, stderr.String())
	}
	t.Log(stdout.String())
	t.Log(stderr.String())

	actualLog := strings.TrimSpace(stdout.String())
	expectedLog := "8136246 Add README.md"
	if actualLog != expectedLog {
		t.Errorf("expected commit log:\n%v\ngot:\n%v", expectedLog, actualLog)
	}
}

// No test cases to verify that HEAD is correctly checked out when the build input is
// unrelated to the input repository, because that's too easy to break by mistake by e.g.
// pushing a new commit to the test project.
