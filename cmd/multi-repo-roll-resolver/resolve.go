// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/proto/git"
)

type outputFormat []map[string][]*git.Commit

// maxBlockedDuration is how long an unmerged CL can block already-landed
// commits from rolling before resolve reports an error. Circularly dependent
// CLs normally land within a few minutes of each other, so anything much
// longer means that one side is stuck and needs a human to intervene.
const maxBlockedDuration = 30 * time.Minute

type depChange struct {
	host    string
	project string
	number  int64
	status  gerritpb.ChangeStatus
}

type destRepo struct {
	remote *url.URL
	rev    string
	branch string
}

func (d destRepo) project() string {
	return strings.Trim(d.remote.Path, "/")
}

var (
	hostIDRegexp   = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)
	changeIDRegexp = regexp.MustCompile(`^I[0-9a-f]{40}$`)
)

func parseDependsOnFooters(msg string) []string {
	return append(parseFooter(msg, "Depends-on"), parseFooter(msg, "Depends-On")...)
}

func parseDepFooter(dep, defaultGitilesHost string) (gitilesHost, changeID string, ok bool) {
	switch strings.Count(dep, ":") {
	case 0:
		id := strings.TrimSpace(dep)
		if !changeIDRegexp.MatchString(id) {
			return "", "", false
		}
		return defaultGitilesHost, id, true
	case 1:
		hostID, id, _ := strings.Cut(dep, ":")
		hostID = strings.ToLower(strings.TrimSpace(hostID))
		id = strings.TrimSpace(id)
		if !hostIDRegexp.MatchString(hostID) || !changeIDRegexp.MatchString(id) {
			return "", "", false
		}
		return hostID + ".googlesource.com", id, true
	default:
		return "", "", false
	}
}

type repoBranchKey struct {
	host    string
	project string
	branch  string
}

// resolve determines the sequence of commit batches that can be safely rolled
// across repos on the given branch without violating `Depends-on` relationships
// between CLs.
//
// It returns:
//   - The ordered list of rollable commit batches (each mapping remote URL to
//     commits in chronological order), omitting any batch with an unsatisfied
//     direct or transitive dependency.
//   - A human-readable error message if any unmerged CL has been blocking
//     already-landed commits from rolling for longer than maxBlockedDuration
//     (relative to now), or an empty string otherwise.
//   - An error if querying Gitiles or Gerrit fails.
func resolve(ctx context.Context, repos []repo, branch string, dest *destRepo, now time.Time, gitilesClient gitilesClient, gerritClient gerritClient) (outputFormat, string, error) {
	branch = strings.TrimPrefix(branch, "refs/heads/")
	destBranch := branch
	if dest != nil && dest.branch != "" {
		destBranch = strings.TrimPrefix(dest.branch, "refs/heads/")
	}

	oldRevisions := make(map[repoBranchKey]string)
	for _, repo := range repos {
		oldRevisions[repoBranchKey{
			host:    repo.remote.Host,
			project: repo.project(),
			branch:  branch,
		}] = repo.oldRev
	}
	if dest != nil {
		oldRevisions[repoBranchKey{
			host:    dest.remote.Host,
			project: dest.project(),
			branch:  destBranch,
		}] = dest.rev
	}

	// Mapping from each CL's change-id to change-ids of CLs that it depends on:
	// 1. The previous CL in the same repository.
	// 2. Any CLs listed in `Depends-on` commit message footers.
	depsGraph := make(map[string]map[string]struct{})
	addEdge := func(parent, child string) {
		if depsGraph[parent] == nil {
			depsGraph[parent] = make(map[string]struct{})
		}
		depsGraph[parent][child] = struct{}{}
	}

	// Gerrit metadata for each revision discovered via a `Depends-on` footer,
	// used to report which CLs are blocking the roll.
	depChanges := make(map[string]depChange)

	// Mapping from each commit that's reverted within the roll range to its
	// revert. Populated before populateGraph is called.
	var reverts map[string]string

	// Revisions whose outgoing Depends-on edges have already been expanded.
	visited := make(map[string]bool)

	// Predefine so it can be called recursively.
	var populateGraph func(*url.URL, string, string) error
	populateGraph = func(parentRemote *url.URL, parentRevision, parentCommitMsg string) error {
		// A commit and its revert cancel out, so the commit's `Depends-on`
		// partners don't need to roll with it. This lets a human unblock the
		// roller by reverting the landed half of a circular dependency whose
		// partner can't land. This check must happen here rather than only
		// at the top level, since the reverted commit may also be reached
		// via another commit's `Depends-on` footer.
		if _, ok := reverts[parentRevision]; ok {
			return nil
		}
		if visited[parentRevision] {
			return nil
		}
		visited[parentRevision] = true

		deps := parseDependsOnFooters(parentCommitMsg)
		for _, dep := range deps {
			gitilesHost, changeID, ok := parseDepFooter(dep, parentRemote.Host)
			if !ok {
				// Ignore invalid deps - this should never happen as they should
				// be validated by the cl-deps-checker and Gerrit submit
				// requirements.
				log.Printf("invalid dep %q for commit %s in %s\n", dep, parentRevision, parentRemote)
				continue
			}
			hostMatches := (dest != nil && dest.remote.Host == gitilesHost) ||
				slices.ContainsFunc(repos, func(r repo) bool { return r.remote.Host == gitilesHost })
			if !hostMatches {
				continue
			}
			reviewHost := gerritHost(gitilesHost)
			branchQuery := fmt.Sprintf("branch:%q", branch)
			if dest != nil && dest.remote.Host == gitilesHost && destBranch != branch {
				branchQuery = fmt.Sprintf("(branch:%q OR branch:%q)", branch, destBranch)
			}
			query := strings.Join([]string{
				"change:" + changeID,
				branchQuery,
			}, " ")
			changes, err := gerritClient.SearchChanges(
				ctx,
				reviewHost,
				query,
				gerritpb.QueryOption_CURRENT_REVISION,
				gerritpb.QueryOption_CURRENT_COMMIT,
			)
			if err != nil {
				return err
			}

			// Skip changes that are in repos not rolled by this roller (and not
			// in the destination repo).
			changes = slices.DeleteFunc(changes, func(c *gerritpb.ChangeInfo) bool {
				_, ok := oldRevisions[repoBranchKey{
					host:    gitilesHost,
					project: c.Project,
					branch:  strings.TrimPrefix(c.Branch, "refs/heads/"),
				}]
				return !ok
			})
			if len(changes) > 1 {
				if slices.ContainsFunc(changes, func(c *gerritpb.ChangeInfo) bool {
					return c.Status != gerritpb.ChangeStatus_ABANDONED
				}) {
					changes = slices.DeleteFunc(changes, func(c *gerritpb.ChangeInfo) bool {
						return c.Status == gerritpb.ChangeStatus_ABANDONED
					})
				} else {
					// If every matching change is ABANDONED, select the newest
					// deterministically so the dependent commit is held back and
					// reported via blockedError rather than aborting the entire
					// resolver.
					latest := slices.MaxFunc(changes, func(a, b *gerritpb.ChangeInfo) int {
						return cmp.Compare(a.Number, b.Number)
					})
					changes = []*gerritpb.ChangeInfo{latest}
				}
			}

			// This shouldn't happen, but if it does we shouldn't abort the
			// roller.
			if len(changes) == 0 {
				continue
			}
			if len(changes) != 1 {
				return fmt.Errorf("change ID %s does not uniquely identify a CL in %s", changeID, reviewHost)
			}

			cl := changes[0]

			// Already traversed this edge, don't process it again to avoid an
			// infinite loop.
			if _, ok := depsGraph[parentRevision][cl.CurrentRevision]; ok {
				continue
			}

			remote, err := url.Parse(fmt.Sprintf("https://%s/%s", gitilesHost, cl.Project))
			if err != nil {
				panic("url parsing error")
			}

			// Gerrit has been seen omitting the current revision's commit
			// info for a CL queried ~2 seconds after it was rebased and
			// submitted. For merged CLs, the message can be taken from the
			// Gitiles log below instead.
			var msg string
			if commit := cl.GetRevisions()[cl.GetCurrentRevision()].GetCommit(); commit != nil {
				msg = commit.Message
			}

			if cl.Status == gerritpb.ChangeStatus_MERGED {
				oldRev := oldRevisions[repoBranchKey{
					host:    gitilesHost,
					project: cl.Project,
					branch:  strings.TrimPrefix(cl.Branch, "refs/heads/"),
				}]
				if cl.CurrentRevision == oldRev {
					continue
				}
				log, err := gitilesClient.Log(ctx, remote, oldRev, cl.CurrentRevision)
				if err != nil {
					return err
				}
				// If the log is empty it means there are no commits between
				// oldRev and the CL revision, i.e. the CL has already been
				// rolled, so no need to account for it during dependency
				// analysis.
				if len(log) == 0 {
					continue
				}
				if msg == "" {
					if i := slices.IndexFunc(log, func(c *git.Commit) bool { return c.Id == cl.CurrentRevision }); i >= 0 {
						msg = log[i].Message
					}
				}
			}

			if msg == "" {
				// Skipping the CL would drop its own `Depends-on` edges and
				// could let one half of a circular dependency roll alone.
				return fmt.Errorf("no commit message found for %s/c/%s/+/%d at revision %s", reviewHost, cl.Project, cl.Number, cl.CurrentRevision)
			}

			addEdge(parentRevision, cl.CurrentRevision)
			depChanges[cl.CurrentRevision] = depChange{
				host:    reviewHost,
				project: cl.Project,
				number:  cl.Number,
				status:  cl.Status,
			}

			if err := populateGraph(remote, cl.CurrentRevision, msg); err != nil {
				return err
			}
		}
		return nil
	}

	commitIndices := make(map[string]int)
	commitRemotes := make(map[string]string)
	commits := make(map[string]*git.Commit)
	logs := make([][]*git.Commit, len(repos))
	for i, repo := range repos {
		if repo.oldRev == repo.newRev {
			continue
		}
		log, err := gitilesClient.Log(ctx, repo.remote, repo.oldRev, repo.newRev)
		if err != nil {
			return nil, "", err
		}
		// Switch from reverse-chronological order to chronological order.
		slices.Reverse(log)
		logs[i] = log
		for j, commit := range log {
			commits[commit.Id] = commit
			commitRemotes[commit.Id] = repo.outputRemote()
			commitIndices[commit.Id] = j
			if j == 0 {
				depsGraph[commit.Id] = nil
			} else {
				// Add an edge to the commit's parent.
				addEdge(commit.Id, log[j-1].Id)
			}
		}
	}

	reverts = findReverts(logs)
	for i, repo := range repos {
		for _, commit := range logs[i] {
			if revert, ok := reverts[commit.Id]; ok {
				// A reverted commit must never roll without its revert, or
				// the integration repo would briefly pin it without its
				// `Depends-on` partners. The edge back to the revert (which
				// already transitively depends on the commit via parent
				// edges) puts both in the same strongly connected component.
				log.Printf("ignoring dependencies of commit %s since it was reverted by %s\n", commit.Id, revert)
				addEdge(commit.Id, revert)
			}
			if err := populateGraph(repo.remote, commit.Id, commit.Message); err != nil {
				return nil, "", err
			}
		}
	}

	groupedCommits := stronglyConnectedComponents(depsGraph)

	// Make an empty list to ensure JSON output is always a list, not null.
	var out = make(outputFormat, 0)

	blocked := make(map[string]bool)
	for _, group := range groupedCommits {
		canRoll := true
		for _, rev := range group {
			// Found a revision that isn't ready to be rolled yet - either the
			// CL is not yet submitted, or it hasn't yet triggered the roller.
			if _, ok := commitIndices[rev]; !ok {
				canRoll = false
				break
			}
			for dep := range depsGraph[rev] {
				if blocked[dep] {
					canRoll = false
					break
				}
			}
			if !canRoll {
				break
			}
		}
		if !canRoll {
			for _, rev := range group {
				blocked[rev] = true
			}
			continue
		}

		// Sort commits in chronological order within each group. It doesn't
		// matter if CLs in multiple repositories end up intermingled as long as
		// each repository's CLs are in the correct order relative to each
		// other.
		slices.SortFunc(group, func(a, b string) int {
			return cmp.Compare(commitIndices[a], commitIndices[b])
		})

		outGroup := make(map[string][]*git.Commit)
		for _, rev := range group {
			remote := commitRemotes[rev]
			outGroup[remote] = append(outGroup[remote], commits[rev])
		}
		out = append(out, outGroup)
	}

	return out, blockedError(depsGraph, depChanges, commits, commitRemotes, now), nil
}

// revertRegexp matches the `This reverts commit <sha>.` line that both Gerrit's
// Revert button/API and a default `git revert` add to the commit message. It
// requires the full 40-character SHA, so it doesn't recognize:
//   - Reverts whose author deleted or reworded that line.
//   - `git revert --reference`, which writes an abbreviated SHA plus the
//     subject and date.
//
// Unrecognized reverts are treated like any other commit, so the reverted
// commit's `Depends-on` footers still block the roll and it must be rolled
// past manually.
var revertRegexp = regexp.MustCompile(`(?m)^This reverts commit ([0-9a-f]{40})\.?\s*$`)

// findReverts returns a mapping from each commit in the given per-repo logs
// (each in chronological order) to the earliest later commit in the same log
// that reverts it.
//
// A commit whose revert has itself been reverted (i.e. relanded) within the
// logs is excluded, since its changes will still be in effect after the roll.
func findReverts(logs [][]*git.Commit) map[string]string {
	revertedBy := make(map[string][]string)
	for _, repoLog := range logs {
		seen := make(map[string]bool)
		for _, commit := range repoLog {
			for _, match := range revertRegexp.FindAllStringSubmatch(commit.GetMessage(), -1) {
				// Reverts of commits that were already rolled don't affect
				// this roll.
				if reverted := match[1]; seen[reverted] {
					revertedBy[reverted] = append(revertedBy[reverted], commit.Id)
				}
			}
			seen[commit.Id] = true
		}
	}

	res := make(map[string]string)
	memo := make(map[string]bool)
	// Predefine so it can be called recursively.
	var isReverted func(string) bool
	isReverted = func(id string) bool {
		if v, ok := memo[id]; ok {
			return v
		}
		memo[id] = false
		// Reverts always come later in history than the commits they revert,
		// so this recursion terminates.
		for _, revert := range revertedBy[id] {
			if !isReverted(revert) {
				memo[id] = true
				res[id] = revert
				break
			}
		}
		return memo[id]
	}
	for id := range revertedBy {
		isReverted(id)
	}
	return res
}

// blockedError returns a human-readable error message if any unmerged CL has
// been blocking landed commits from rolling for longer than
// maxBlockedDuration, or an empty string otherwise.
func blockedError(
	depsGraph map[string]map[string]struct{},
	depChanges map[string]depChange,
	commits map[string]*git.Commit,
	commitRemotes map[string]string,
	now time.Time,
) string {
	var overdue []depChange
	seen := make(map[string]bool)
	blockedRemotes := make(map[string]bool)
	for dependent, deps := range depsGraph {
		commit, ok := commits[dependent]
		if !ok {
			continue
		}
		for dep := range deps {
			if _, ok := commits[dep]; ok {
				continue
			}
			cl, ok := depChanges[dep]
			if !ok {
				// Every edge to a revision outside the roll range should come
				// from a `Depends-on` footer, which is always recorded. This
				// is only used for reporting, so don't abort the roll if that
				// invariant is violated.
				log.Printf("no Gerrit metadata for dependency %s of %s\n", dep, dependent)
				continue
			}
			log.Printf("commit %s blocked on https://%s/c/%s/+/%d (%s)\n", dependent, cl.host, cl.project, cl.number, cl.status)
			// A MERGED blocker only landed after the revision this build
			// resolved to, so a subsequent build will roll it without human
			// intervention.
			if cl.status == gerritpb.ChangeStatus_MERGED {
				continue
			}
			// Gerrit rewrites the committer on submit for the repos this is
			// used with, so committer time is approximately when the commit
			// landed.
			ts := commit.GetCommitter().GetTime()
			if ts != nil && now.Sub(ts.AsTime()) > maxBlockedDuration {
				remote := commitRemotes[dependent]
				if u, err := parseRemoteURL(remote); err == nil {
					remote = u.String()
				}
				blockedRemotes[remote] = true
				if !seen[dep] {
					seen[dep] = true
					overdue = append(overdue, cl)
				}
			}
		}
	}
	if len(overdue) == 0 {
		return ""
	}
	slices.SortFunc(overdue, func(a, b depChange) int {
		return cmp.Or(cmp.Compare(a.host, b.host), cmp.Compare(a.project, b.project), cmp.Compare(a.number, b.number))
	})
	links := make([]string, len(overdue))
	for i, cl := range overdue {
		links[i] = fmt.Sprintf("[%s/%d](https://%s/c/%s/+/%d)", cl.project, cl.number, cl.host, cl.project, cl.number)
	}
	var repoLinks []string
	for _, remote := range slices.Sorted(maps.Keys(blockedRemotes)) {
		name := remote
		if u, err := url.Parse(remote); err == nil {
			name = strings.Trim(u.Path, "/")
		}
		repoLinks = append(repoLinks, fmt.Sprintf("[%s](%s)", name, remote))
	}
	return fmt.Sprintf(
		"Rolls of %s have been blocked for over %dm by unlanded dependencies: %s. "+
			"Land them, or if they can't land, revert the landed commits "+
			"that depend on them.",
		strings.Join(repoLinks, ", "),
		int(maxBlockedDuration.Minutes()),
		strings.Join(links, ", "),
	)
}
