// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

const (
	testHost       = "example.googlesource.com"
	testReviewHost = "example-review.googlesource.com"
	testProject    = "repo"
)

// fakeRemote is a local git "server" that strategies' https:// URLs are
// redirected to via `url.<base>.insteadOf`.
type fakeRemote struct {
	t      *testing.T
	server string // Bare repo acting as the remote.
	work   string // Scratch clone used to create commits.
}

func newFakeRemote(t *testing.T) *fakeRemote {
	t.Helper()
	root := t.TempDir()
	r := &fakeRemote{
		t:      t,
		server: filepath.Join(root, "server", testProject),
		work:   filepath.Join(root, "work"),
	}
	// Isolate from the user's git config (e.g. sso:// rewrites) and redirect
	// https://example.googlesource.com/ to the local server over file://, which
	// supports shallow fetches.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+filepath.Join(root, "server")+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://"+testHost+"/")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.com")
	}

	runGit(t, "", "init", "--quiet", "--bare", "--initial-branch=main", r.server)
	runGit(t, r.server, "config", "uploadpack.allowAnySHA1InWant", "true")
	runGit(t, "", "init", "--quiet", "--initial-branch=main", r.work)
	runGit(t, r.work, "remote", "add", "origin", r.server)
	return r
}

// commit writes files in the work repo, commits them, and returns the hash.
func (r *fakeRemote) commit(msg string, files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(r.work, name), []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
		runGit(r.t, r.work, "add", name)
	}
	runGit(r.t, r.work, "commit", "--quiet", "-m", msg)
	return runGit(r.t, r.work, "rev-parse", "HEAD")
}

func (r *fakeRemote) push(rev, ref string) {
	r.t.Helper()
	runGit(r.t, r.work, "push", "--quiet", "--force", "origin", rev+":"+ref)
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %s\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func isShallow(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git", "shallow"))
	return err == nil
}

// setUpStaleBase creates a base commit, pushes a change based on it, then
// advances main by several commits (including one touching a file the change
// doesn't touch), returning the input for checking out the change on top of
// main.
func setUpStaleBase(t *testing.T, r *fakeRemote, changeFiles map[string]string) *buildbucketpb.Build_Input {
	t.Helper()
	base := r.commit("base", map[string]string{
		"a.txt":   "a\n",
		"b.txt":   "b1\nb2\nb3\n",
		"recipes": "v1\n",
	})
	r.push(base, "refs/heads/main")

	change := r.commit("change", changeFiles)
	r.push(change, "refs/changes/45/12345/1")

	runGit(t, r.work, "checkout", "--quiet", base)
	r.commit("main 1", map[string]string{"b.txt": "b1\nb2-main\nb3\n"})
	for i := range 5 {
		r.commit("filler", map[string]string{"filler.txt": strings.Repeat("x", i+1)})
	}
	parent := r.commit("roll recipes", map[string]string{"recipes": "v2\n"})
	r.push(parent, "refs/heads/main")

	return &buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{
			Host:    testHost,
			Project: testProject,
			Id:      parent,
			Ref:     "refs/heads/main",
		},
		GerritChanges: []*buildbucketpb.GerritChange{{
			Host:     testReviewHost,
			Project:  testProject,
			Change:   12345,
			Patchset: 1,
		}},
	}
}

var testRepoURL = url.URL{Scheme: "https", Host: testHost, Path: testProject}

func TestShallowRebaseMatchesFullRebase(t *testing.T) {
	r := newFakeRemote(t)
	input := setUpStaleBase(t, r, map[string]string{"a.txt": "a-changed\n"})
	ctx := t.Context()

	shallowDir, fullDir := t.TempDir(), t.TempDir()
	if err := CheckoutWithOptions(ctx, input, testRepoURL, "", shallowDir, Options{ShallowRebase: true}); err != nil {
		t.Fatalf("shallow checkout failed: %s", err)
	}
	if err := Checkout(ctx, input, testRepoURL, "", fullDir); err != nil {
		t.Fatalf("full checkout failed: %s", err)
	}

	if !isShallow(shallowDir) {
		t.Errorf("expected shallow checkout to be used, but repo is not shallow (fell back?)")
	}
	if isShallow(fullDir) {
		t.Errorf("expected full checkout to not be shallow")
	}
	shallowTree := runGit(t, shallowDir, "rev-parse", "HEAD^{tree}")
	fullTree := runGit(t, fullDir, "rev-parse", "HEAD^{tree}")
	if shallowTree != fullTree {
		t.Errorf("shallow rebase tree %s != full rebase tree %s", shallowTree, fullTree)
	}
	if got := readFile(t, filepath.Join(shallowDir, "a.txt")); got != "a-changed\n" {
		t.Errorf("change not applied: a.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(shallowDir, "recipes")); got != "v2\n" {
		t.Errorf("not rebased onto parent: recipes = %q", got)
	}
	if got := runGit(t, shallowDir, "rev-parse", "HEAD~1"); got != input.GitilesCommit.Id {
		t.Errorf("HEAD~1 = %s, want parent %s", got, input.GitilesCommit.Id)
	}
}

func TestShallowRebaseMergeConflict(t *testing.T) {
	r := newFakeRemote(t)
	// Conflicts with "main 1", which also edits the second line of b.txt.
	input := setUpStaleBase(t, r, map[string]string{"b.txt": "b1\nb2-change\nb3\n"})
	dir := t.TempDir()

	err := CheckoutWithOptions(t.Context(), input, testRepoURL, "", dir, Options{ShallowRebase: true})
	if err == nil {
		t.Fatal("expected merge conflict error")
	}
	if _, ok := errors.AsType[mergeConflictError](err); !ok {
		t.Errorf("expected mergeConflictError, got %T: %s", err, err)
	}
	var infraErr interface{ IsInfraFailure() bool }
	if !errors.As(err, &infraErr) || infraErr.IsInfraFailure() {
		t.Errorf("expected a non-infra failure, got: %s", err)
	}
	if isShallow(dir) {
		t.Errorf("expected the conflict to be confirmed with a full checkout")
	}
}

// Reproduces a CL that's already merged and whose lines were later modified
// upstream: the full rebase sees the CL is already upstream and is a no-op,
// but the shallow rebase re-applies it and conflicts. The conflict must be
// retried with a full checkout rather than reported.
func TestShallowRebaseConflictOnMergedChangeRetriesFull(t *testing.T) {
	r := newFakeRemote(t)
	base := r.commit("base", map[string]string{"recipes": "v1\n"})
	r.push(base, "refs/heads/main")
	change := r.commit("roll recipes (the CL)", map[string]string{"recipes": "v1-cl\n"})
	r.push(change, "refs/changes/45/12345/1")
	r.push(change, "refs/heads/main") // The CL gets merged.
	parent := r.commit("later roll", map[string]string{"recipes": "v2\n"})
	r.push(parent, "refs/heads/main")

	input := &buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{Host: testHost, Project: testProject, Id: parent, Ref: "refs/heads/main"},
		GerritChanges: []*buildbucketpb.GerritChange{{Host: testReviewHost, Project: testProject, Change: 12345, Patchset: 1}},
	}
	dir := t.TempDir()

	if err := CheckoutWithOptions(t.Context(), input, testRepoURL, "", dir, Options{ShallowRebase: true}); err != nil {
		t.Fatalf("expected retry with full checkout to succeed, got: %s", err)
	}
	if isShallow(dir) {
		t.Errorf("expected a full checkout after the shallow conflict")
	}
	if got := runGit(t, dir, "rev-parse", "HEAD"); got != parent {
		t.Errorf("HEAD = %s, want parent %s (merged change should be a no-op)", got, parent)
	}
}

func TestShallowRebaseFallsBackOnFailure(t *testing.T) {
	r := newFakeRemote(t)
	input := setUpStaleBase(t, r, map[string]string{"a.txt": "a-changed\n"})
	// Replace the change with a parentless commit, for which `HEAD~1` doesn't
	// exist, so the shallow rebase fails with a non-conflict error.
	runGit(t, r.work, "checkout", "--quiet", "--orphan", "orphan")
	runGit(t, r.work, "rm", "--quiet", "-rf", ".")
	orphan := r.commit("orphan", map[string]string{"c.txt": "c\n"})
	r.push(orphan, "refs/changes/45/12345/1")
	dir := t.TempDir()

	if err := CheckoutWithOptions(t.Context(), input, testRepoURL, "", dir, Options{ShallowRebase: true}); err != nil {
		t.Fatalf("expected fallback to full checkout to succeed, got: %s", err)
	}
	if isShallow(dir) {
		t.Errorf("expected fallback to a full (non-shallow) checkout")
	}
	if got := readFile(t, filepath.Join(dir, "c.txt")); got != "c\n" {
		t.Errorf("change not applied: c.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "recipes")); got != "v2\n" {
		t.Errorf("not rebased onto parent: recipes = %q", got)
	}
}

func TestShallowRebaseIgnoredWithoutOption(t *testing.T) {
	r := newFakeRemote(t)
	input := setUpStaleBase(t, r, map[string]string{"a.txt": "a-changed\n"})
	dir := t.TempDir()

	if err := CheckoutWithOptions(t.Context(), input, testRepoURL, "", dir, Options{}); err != nil {
		t.Fatal(err)
	}
	if isShallow(dir) {
		t.Errorf("expected full checkout when ShallowRebase is not set")
	}
}

func TestShallowCheckoutChangeWithoutParent(t *testing.T) {
	r := newFakeRemote(t)
	input := setUpStaleBase(t, r, map[string]string{"a.txt": "a-changed\n"})
	input.GitilesCommit = nil
	strat, err := newStrategy(input, testRepoURL, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	change, ok := strat.(checkoutChange)
	if !ok || change.parent != nil {
		t.Fatalf("expected checkoutChange with nil parent, got %T %s", strat, strat)
	}
	change.shallow = true
	dir := t.TempDir()

	if err := runStrategy(t.Context(), change, testRepoURL, dir); err != nil {
		t.Fatal(err)
	}
	if !isShallow(dir) {
		t.Errorf("expected a --depth=1 checkout")
	}
	if got := readFile(t, filepath.Join(dir, "a.txt")); got != "a-changed\n" {
		t.Errorf("change not checked out: a.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "recipes")); got != "v1\n" {
		t.Errorf("expected no rebase: recipes = %q", got)
	}
}

// On a stack main <- A <- B, a shallow rebase of B only applies B's own
// commit, silently dropping A, whereas a full rebase applies both. The
// shallow path can't detect this itself, which is why callers must only set
// ShallowRebase for changes with no unmerged ancestors.
func TestShallowRebaseDropsStackedParent(t *testing.T) {
	r := newFakeRemote(t)
	base := r.commit("base", map[string]string{"recipes": "v1\n"})
	r.push(base, "refs/heads/main")
	a := r.commit("A", map[string]string{"a.txt": "from A\n"})
	r.push(a, "refs/changes/44/12344/1")
	b := r.commit("B", map[string]string{"b.txt": "from B\n"})
	r.push(b, "refs/changes/45/12345/1")
	runGit(t, r.work, "checkout", "--quiet", base)
	parent := r.commit("roll recipes", map[string]string{"recipes": "v2\n"})
	r.push(parent, "refs/heads/main")

	input := &buildbucketpb.Build_Input{
		GitilesCommit: &buildbucketpb.GitilesCommit{Host: testHost, Project: testProject, Id: parent, Ref: "refs/heads/main"},
		GerritChanges: []*buildbucketpb.GerritChange{{Host: testReviewHost, Project: testProject, Change: 12345, Patchset: 1}},
	}
	ctx := t.Context()
	shallowDir, fullDir := t.TempDir(), t.TempDir()
	if err := CheckoutWithOptions(ctx, input, testRepoURL, "", shallowDir, Options{ShallowRebase: true}); err != nil {
		t.Fatalf("shallow checkout failed: %s", err)
	}
	if err := Checkout(ctx, input, testRepoURL, "", fullDir); err != nil {
		t.Fatalf("full checkout failed: %s", err)
	}

	for _, dir := range []string{shallowDir, fullDir} {
		if got := readFile(t, filepath.Join(dir, "b.txt")); got != "from B\n" {
			t.Errorf("%s: B not applied: b.txt = %q", dir, got)
		}
		if got := readFile(t, filepath.Join(dir, "recipes")); got != "v2\n" {
			t.Errorf("%s: not rebased onto parent: recipes = %q", dir, got)
		}
	}
	if got := readFile(t, filepath.Join(fullDir, "a.txt")); got != "from A\n" {
		t.Errorf("full checkout should include A: a.txt = %q", got)
	}
	if !isShallow(shallowDir) {
		t.Fatalf("expected the shallow path to succeed without falling back")
	}
	if _, err := os.Stat(filepath.Join(shallowDir, "a.txt")); !os.IsNotExist(err) {
		t.Errorf("expected the shallow rebase to drop A's a.txt, got err=%v", err)
	}
}
