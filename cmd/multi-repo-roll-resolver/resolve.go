// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strings"

	gerritpb "go.chromium.org/luci/common/proto/gerrit"
	"go.chromium.org/luci/common/proto/git"
)

type outputFormat []map[string][]*git.Commit

func resolve(ctx context.Context, repos []repo, branch string, gitilesClient gitilesClient, gerritClient gerritClient) (outputFormat, error) {
	oldRevisions := make(map[string]string)
	for _, repo := range repos {
		oldRevisions[repo.remote.String()] = repo.oldRev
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

	// Predefine so it can be called recursively.
	var populateGraph func(*url.URL, string, string) error
	populateGraph = func(parentRemote *url.URL, parentRevision, parentCommitMsg string) error {
		deps := append(parseFooter(parentCommitMsg, "Depends-on"), parseFooter(parentCommitMsg, "Depends-On")...)
		for _, dep := range deps {
			var changeID string
			var gitilesHost string
			switch strings.Count(dep, ":") {
			case 0:
				changeID = dep
				gitilesHost = parentRemote.Host
			case 1:
				var hostID string
				hostID, changeID, _ = strings.Cut(dep, ":")
				gitilesHost = hostID + ".googlesource.com"
			default:
				// Ignore invalid deps - this should never happen as they should
				// be validated by the cl-deps-checker and Gerrit submit
				// requirements.
				log.Printf("invalid dep %q for commit %s in %s\n", dep, parentRevision, parentRemote)
				continue
			}
			gerritHost := strings.Replace(gitilesHost, ".", "-review.", 1)
			query := strings.Join([]string{
				"change:" + changeID,
				"branch:" + branch,
			}, " ")
			changes, err := gerritClient.SearchChanges(ctx, gerritHost, query)
			if err != nil {
				return err
			}

			// Skip changes that are in repos not rolled by this roller.
			changes = slices.DeleteFunc(changes, func(c *gerritpb.ChangeInfo) bool {
				for _, repo := range repos {
					if repo.remote.Host == gitilesHost &&
						strings.TrimPrefix(repo.remote.Path, "/") == c.Project {
						return false
					}
				}
				return true
			})

			// This shouldn't happen, but if it does we shouldn't abort the
			// roller.
			if len(changes) == 0 {
				continue
			}
			if len(changes) != 1 {
				return fmt.Errorf("change ID %s does not uniquely identify a CL in %s", changeID, gerritHost)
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

			if cl.Status == gerritpb.ChangeStatus_MERGED {
				oldRev := oldRevisions[remote.String()]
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
			}

			addEdge(parentRevision, cl.CurrentRevision)

			msg := cl.Revisions[cl.CurrentRevision].Commit.Message
			if err := populateGraph(remote, cl.CurrentRevision, msg); err != nil {
				return err
			}
		}
		return nil
	}

	commitIndices := make(map[string]int)
	commitRemotes := make(map[string]string)
	commits := make(map[string]*git.Commit)
	for _, repo := range repos {
		log, err := gitilesClient.Log(ctx, repo.remote, repo.oldRev, repo.newRev)
		if err != nil {
			return nil, err
		}
		// Switch from reverse-chronological order to chronological order.
		slices.Reverse(log)
		for i, commit := range log {
			commits[commit.Id] = commit
			commitRemotes[commit.Id] = repo.remote.String()
			commitIndices[commit.Id] = i
			if i == 0 {
				depsGraph[commit.Id] = nil
			} else {
				// Add an edge to the commit's parent.
				addEdge(commit.Id, log[i-1].Id)
			}
			if err := populateGraph(repo.remote, commit.Id, commit.Message); err != nil {
				return nil, err
			}
		}
	}

	groupedCommits := stronglyConnectedComponents(depsGraph)

	// Make an empty list to ensure JSON output is always a list, not null.
	var out = make(outputFormat, 0)

	for i, group := range groupedCommits {
		canRoll := true
		for _, rev := range group {
			// Found a revision that isn't ready to be rolled yet - either the
			// CL is not yet submitted, or it hasn't yet triggered the roller.
			if _, ok := commitIndices[rev]; !ok {
				canRoll = false
				break
			}
		}
		if !canRoll {
			groupedCommits = groupedCommits[:i]
			break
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

	return out, nil
}
