// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// This is a thin wrapper around the IssueTracker API. It's specifically intended
// for use by the tree-closer, which needs to open an issue for every time it closes
// the tree.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"

	"go.fuchsia.dev/infra/issuetracker"
)

func main() {
	newIssueCmd := flag.NewFlagSet("new-issue", flag.ExitOnError)
	summary := newIssueCmd.String("summary", "", "title of the issue")
	description := newIssueCmd.String("description", "", "issue body text")
	componentID := newIssueCmd.Int64("component-id", 0, "component to file under")

	markAsFixedCmd := flag.NewFlagSet("mark-as-fixed", flag.ExitOnError)
	issueId := markAsFixedCmd.String("issue-id", "", "issue id")

	if len(os.Args) < 2 {
		log.Fatalf("expected subcommand")
	}

	switch os.Args[1] {
	case newIssueCmd.Name():
		newIssueCmd.Parse(os.Args[2:])
		err := createNewIssue(*summary, *description, *componentID)
		if err != nil {
			log.Fatalf("failed to create issue: %s", err)
		}
	case markAsFixedCmd.Name():
		markAsFixedCmd.Parse(os.Args[2:])
		err := markIssueAsFixed(*issueId)
		if err != nil {
			log.Fatalf("failed to mark issue as fixed and close issue: %s", err)
		}
	default:
		log.Fatalf("invalid subcommand: %q", os.Args[1])
	}
}

func createNewIssue(summary, description string, componentID int64) error {
	mr, err := issuetracker.NewIssueTrackerFromLUCIContext()
	if err != nil {
		return err
	}
	req := issuetracker.Issue{
		IssueState: issuetracker.IssueState{
			ComponentID: strconv.Itoa(int(componentID)),
			Type:        "BUG",
			Status:      "NEW",
			Priority:    "P2",
			Severity:    "S2",
			Title:       summary,
			AccessLimit: issuetracker.AccessLimit{
				AccessLevel: "LIMIT_VIEW_TRUSTED",
			},
		},
		IssueComment: issuetracker.IssueComment{
			Comment:        description,
			FormattingMode: "MARKDOWN",
		},
	}

	resp, err := mr.AddIssue(req)
	if err != nil {
		return err
	}
	output, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	fmt.Println(string(output))
	return nil
}

func markIssueAsFixed(issueId string) error {
	issueTrackerClient, err := issuetracker.NewIssueTrackerFromLUCIContext()
	if err != nil {
		return err
	}
	issue, err := issueTrackerClient.GetIssue(issueId)
	if err != nil {
		return err
	}
	issueState := issue.IssueState

	request := issuetracker.ModifyIssueRequest{
		AddMask: "status",
		Add: issuetracker.IssueState{
			ComponentID: issueState.ComponentID,
			Type:        issueState.Type,
			Status:      "FIXED",
			Priority:    issueState.Priority,
			Severity:    issueState.Severity,
			AccessLimit: issueState.AccessLimit,
		},
	}
	updatedIssue, err := issueTrackerClient.ModifyIssue(request, issueId)
	if err != nil {
		return err
	}
	output, err := json.Marshal(updatedIssue)
	if err != nil {
		return err
	}
	fmt.Println(string(output))
	return nil
}
