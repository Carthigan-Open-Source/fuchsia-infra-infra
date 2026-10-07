// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package git

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strconv"

	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/scopes"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/logging"
	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.fuchsia.dev/infra/checkout"
	rbc "go.fuchsia.dev/infra/cmd/recipe_wrapper/checkout"
	"go.fuchsia.dev/infra/cmd/recipe_wrapper/props"
	"go.fuchsia.dev/infra/gerrit"
	"go.fuchsia.dev/infra/gitiles"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	// Fallback ref to fetch, when build has no input, e.g. when the build is manually
	// triggered with LUCI scheduler, or when the recipes_host_override property is set.
	FallbackRef = "refs/heads/main"

	// Default integration.git remote, for when build has no input, e.g. when
	// the build is manually triggered with LUCI scheduler.
	defaultIntegrationRemote = "https://fuchsia.googlesource.com/integration"

	// If set to true, always fetch the full integration history when
	// checking out an integration change, rather than doing a shallow rebase.
	disableShallowCheckoutProperty = "recipe_wrapper_disable_shallow_checkout"
)

// resolveRef returns a resolved sha1 from a ref e.g. refs/heads/main.
func resolveRef(ctx context.Context, host, project, ref string) (string, error) {
	authClient, err := auth.NewAuthenticator(ctx, auth.SilentLogin, auth.Options{Scopes: []string{scopes.Gerrit}}).Client()
	if err != nil {
		return "", fmt.Errorf("could not initialize auth client: %w", err)
	}
	client, err := gitiles.NewClient(host, project, authClient)
	if err != nil {
		return "", fmt.Errorf("could not initialize gitiles client: %w", err)
	}
	return client.LatestCommit(ctx, ref)
}

// resolveGitilesRef returns the ref associated with the build's input.
//
// If the build input has a GitilesCommit, return GitilesCommit.Ref.
//
// If the build input only has a GerritChange, query change info from Gerrit and
// return the ref.
// Note that this is the ref that the change targets i.e. refs/heads/*, not the
// magic change ref, e.g. refs/changes/*.
//
// If the build input has neither, return the FallbackRef.
func resolveGitilesRef(ctx context.Context, buildInput *buildbucketpb.Build_Input, FallbackRef string) (string, error) {
	if buildInput.GitilesCommit != nil {
		return buildInput.GitilesCommit.Ref, nil
	}
	if len(buildInput.GerritChanges) > 0 {
		client, err := newGerritClient(ctx, buildInput.GerritChanges[0].Host, buildInput.GerritChanges[0].Project)
		if err != nil {
			return "", err
		}
		resp, err := client.GetChange(ctx, buildInput.GerritChanges[0].Change)
		if err != nil {
			return "", err
		}
		return resp.Ref, nil
	}
	return FallbackRef, nil
}

// EnsureGitilesCommit ensures that the incoming build always has an
// Input.GitilesCommit. This ensures that this build and any child builds
// always use a consistent HEAD.
//
// The host and project for the GitilesCommit are determined by the
// `ResolveRepo` strategy, with the fallback remote being either the default
// integration remote set in this file, or the override set by the
// `recipe_integration_remote` property.
func EnsureGitilesCommit(ctx context.Context, build *buildbucketpb.Build) error {
	if build.Input.GitilesCommit != nil {
		return nil
	}
	fallbackRemote, err := props.String(build, "recipe_integration_remote")
	if err != nil {
		return err
	}
	if fallbackRemote == "" {
		fallbackRemote = defaultIntegrationRemote
	}
	host, project, err := rbc.ResolveRepo(build.Input, fallbackRemote)
	if err != nil {
		return fmt.Errorf("failed to resolve host and project: %w", err)
	}
	ref, err := resolveGitilesRef(ctx, build.Input, FallbackRef)
	if err != nil {
		return fmt.Errorf("failed to resolve gitiles ref: %w", err)
	}
	revision, err := resolveRef(ctx, host, project, ref)
	if err != nil {
		return fmt.Errorf("failed to resolve %s HEAD: %w", ref, err)
	}
	build.Input.GitilesCommit = &buildbucketpb.GitilesCommit{
		Host:    host,
		Project: project,
		Id:      revision,
		Ref:     ref,
	}
	return nil
}

// CheckoutIntegration checks out the integration.git repo and returns the path
// to the directory containing the checkout.
func CheckoutIntegration(ctx context.Context, build *buildbucketpb.Build) (string, error) {
	// Do a checkout in a temporary directory to avoid checkout conflicts with
	// the recipe's working directory.
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	integrationDir, err := os.MkdirTemp(cwd, "integration-checkout")
	if err != nil {
		return integrationDir, err
	}
	integrationURL, integrationBaseRevision, err := resolveIntegration(ctx, build)
	if err != nil {
		return integrationDir, err
	}
	logging.Infof(ctx, "Using integration base revision %s/+/%s", integrationURL, integrationBaseRevision)
	if err := props.SetBuildInputProperty(build, "integration_base_revision", integrationBaseRevision); err != nil {
		return integrationDir, err
	}
	tctx, cancel := context.WithTimeout(ctx, rbc.DefaultCheckoutTimeout)
	defer cancel()
	opts := integrationCheckoutOptions(tctx, build, integrationURL)
	if err := checkout.CheckoutWithOptions(tctx, build.Input, *integrationURL, integrationBaseRevision, integrationDir, opts); err != nil {
		return integrationDir, fmt.Errorf("failed to checkout integration repo: %w", err)
	}
	return integrationDir, nil
}

// integrationCheckoutOptions decides whether the integration checkout can use
// a shallow rebase, which avoids fetching the full integration history when
// the build is testing an integration change.
//
// A shallow rebase is only used if the build input has an integration change
// to rebase onto a parent commit, and Gerrit confirms that the change is a
// single non-merge commit that isn't stacked on other unmerged changes. Any error
// while checking results in a regular full checkout.
func integrationCheckoutOptions(ctx context.Context, build *buildbucketpb.Build, integrationURL *url.URL) checkout.Options {
	disabled, err := props.Bool(build, disableShallowCheckoutProperty)
	if err != nil {
		logging.Warningf(ctx, "Not using shallow integration checkout: failed to read %s property: %s", disableShallowCheckoutProperty, err)
		return checkout.Options{}
	}
	if disabled {
		logging.Infof(ctx, "Not using shallow integration checkout: disabled by %s property", disableShallowCheckoutProperty)
		return checkout.Options{}
	}
	hasChange, err := rbc.HasRepoChange(build.Input, integrationURL.String())
	if err != nil {
		logging.Warningf(ctx, "Not using shallow integration checkout: failed to check repo change: %s", err)
		return checkout.Options{}
	}
	if !hasChange || build.Input.GitilesCommit == nil {
		// No integration change to rebase, so the checkout is already shallow.
		return checkout.Options{}
	}

	change := build.Input.GerritChanges[0]
	safe, reason, err := isShallowRebaseSafeFn(ctx, change)
	if err != nil {
		logging.Warningf(ctx, "Not using shallow integration checkout: failed to query Gerrit: %s", err)
		return checkout.Options{}
	}
	if !safe {
		logging.Infof(ctx, "Not using shallow integration checkout: %s", reason)
		return checkout.Options{}
	}
	logging.Infof(ctx, "Using shallow integration checkout: %s", reason)
	return checkout.Options{ShallowRebase: true}
}

// newGerritClient returns an authenticated Gerrit client for host and project.
func newGerritClient(ctx context.Context, host, project string) (*gerrit.Client, error) {
	authClient, err := auth.NewAuthenticator(ctx, auth.SilentLogin, auth.Options{Scopes: []string{scopes.Gerrit}}).Client()
	if err != nil {
		return nil, fmt.Errorf("could not initialize auth client: %w", err)
	}
	client, err := gerrit.NewClient(host, project, authClient)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize gerrit client: %w", err)
	}
	return client, nil
}

// isShallowRebaseSafeFn is overridden in tests to avoid querying Gerrit.
var isShallowRebaseSafeFn = isShallowRebaseSafe

// isShallowRebaseSafe queries Gerrit to determine whether the given change
// can be checked out with a shallow rebase, returning a human-readable reason.
func isShallowRebaseSafe(ctx context.Context, change *buildbucketpb.GerritChange) (bool, string, error) {
	client, err := newGerritClient(ctx, change.Host, change.Project)
	if err != nil {
		return false, "", err
	}
	info, err := client.GetChange(ctx, change.Change, gerritpb.QueryOption_ALL_REVISIONS, gerritpb.QueryOption_ALL_COMMITS)
	if err != nil {
		return false, "", err
	}
	related, err := client.GetRelatedChanges(ctx, change.Change, strconv.FormatInt(change.Patchset, 10))
	if err != nil {
		return false, "", err
	}
	safe, reason := canShallowRebase(change, info, related.GetChanges())
	return safe, reason, nil
}

// canShallowRebase returns whether the given patchset of a change is an open
// change consisting of a single non-merge commit with no unmerged ancestors
// in its relation chain, along with a human-readable reason.
//
// related is Gerrit's relation chain, ordered from descendants to ancestors.
func canShallowRebase(change *buildbucketpb.GerritChange, info *gerritpb.ChangeInfo, related []*gerritpb.GetRelatedChangesResponse_ChangeAndCommit) (bool, string) {
	// If the change is already merged (or its content landed some other way),
	// a full rebase sees that the change is already upstream and applies
	// nothing, but a shallow rebase can't see that and would re-apply the
	// change, likely causing spurious conflicts. So only use a shallow rebase
	// for open changes.
	if status := info.GetStatus(); status != gerritpb.ChangeStatus_NEW {
		return false, fmt.Sprintf("change status is %s, not NEW", status)
	}
	var commit *gerritpb.CommitInfo
	for _, rev := range info.GetRevisions() {
		if int64(rev.GetNumber()) == change.Patchset {
			commit = rev.GetCommit()
			break
		}
	}
	if commit == nil {
		return false, fmt.Sprintf("could not find commit info for patchset %d", change.Patchset)
	}
	if n := len(commit.GetParents()); n != 1 {
		return false, fmt.Sprintf("patchset %d commit has %d parents", change.Patchset, n)
	}
	// A shallow rebase only applies the change's own commit, so any unmerged
	// (open or abandoned) ancestor would be silently dropped.
	if len(related) > 0 {
		self := slices.IndexFunc(related, func(r *gerritpb.GetRelatedChangesResponse_ChangeAndCommit) bool {
			return r.GetNumber() == change.Change
		})
		if self < 0 {
			return false, "change not found in its relation chain"
		}
		for _, r := range related[self+1:] {
			if r.GetStatus() != gerritpb.ChangeStatus_MERGED {
				if r.GetNumber() == 0 {
					return false, fmt.Sprintf("change is stacked on unmerged commit %s", r.GetCommit().GetId())
				}
				return false, fmt.Sprintf("change is stacked on %s change %d (patchset %d)", r.GetStatus(), r.GetNumber(), r.GetPatchset())
			}
		}
	}
	return true, fmt.Sprintf("patchset %d is a single commit with no unmerged ancestors", change.Patchset)
}

// resolveIntegration resolves the integration URL and revision to checkout.
//
// If the `recipes_host_override` property is specified, then override the
// integration host.
//
// If the `recipes_integration_project_override` property is specified, then
// override the integration project.
//
// If the `integration_base_revision` property is set, use this revision.
func resolveIntegration(ctx context.Context, build *buildbucketpb.Build) (*url.URL, string, error) {
	recipesHostOverride, err := props.String(build, "recipes_host_override")
	if err != nil {
		return nil, "", err
	}
	recipesIntegrationProjectOverride, err := props.String(build, "recipes_integration_project_override")
	if err != nil {
		return nil, "", err
	}
	integrationURL, err := rbc.ResolveIntegrationURL(build.Input, recipesHostOverride, recipesIntegrationProjectOverride)
	if err != nil {
		return nil, "", err
	}

	baseRevisionProperty, err := props.String(build, "integration_base_revision")
	if err != nil {
		return nil, "", err
	}
	if baseRevisionProperty != "" {
		// If `integration_base_revision` is set then we're probably running as
		// a subbuild and `integration_base_revision` is the revision resolved
		// by the parent build, so we should use the same revision.
		return integrationURL, baseRevisionProperty, nil
	}

	commit := build.Input.GitilesCommit
	if integrationURL.Host == commit.Host && integrationURL.Path == commit.Project {
		// Either the build was triggered on an integration change and we
		// already resolved a base revision with `ensureGitilesCommit`, or the
		// build was triggered by a specific integration commit.  In either case
		// we want to use that resolved revision to ensure we check out the same
		// version of integration as the recipe.
		return integrationURL, commit.Id, nil
	}

	// Otherwise we haven't yet resolved an integration base revision, so we
	// need to choose the correct integration ref to resolve and then resolve
	// that ref to a revision.
	ref, err := chooseRef(build)
	if err != nil {
		return nil, "", err
	}

	revision, err := resolveRef(ctx, integrationURL.Host, integrationURL.Path, ref)
	if err != nil {
		return nil, "", fmt.Errorf("failed to resolve integration HEAD: %w", err)
	}

	return integrationURL, revision, nil
}

func chooseRef(build *buildbucketpb.Build) (string, error) {
	overrideRef, err := props.String(build, "recipes_integration_ref_override")
	if err != nil {
		return "", err
	}
	var ref string
	if overrideRef != "" {
		ref = overrideRef
	} else if build.Input.GitilesCommit.Ref != "" {
		// This assumes that for every ref `refs/heads/foo` of every repository
		// pinned in integration that we care about submitting changes to, there
		// exists a corresponding ref `refs/heads/foo` in the integration
		// repository.
		ref = build.Input.GitilesCommit.Ref
	} else {
		ref = FallbackRef
	}

	refMapping := &structpb.Struct{}
	if err := props.Proto(build, "recipes_integration_ref_mapping", refMapping); err != nil {
		return "", err
	}

	if rawMappedRef, ok := refMapping.AsMap()[ref]; ok {
		if mappedRef, ok := rawMappedRef.(string); ok {
			ref = mappedRef
		} else {
			return "", fmt.Errorf(
				"invalid type for recipes_integration_ref_mapping value: %+v",
				rawMappedRef)
		}
	}

	return ref, nil
}
