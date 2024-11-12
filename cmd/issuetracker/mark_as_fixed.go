// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"encoding/json"
	"fmt"

	"github.com/maruel/subcommands"
	"go.fuchsia.dev/infra/issuetracker"
)

func cmdMarkAsFixed() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "mark-as-fixed -issue-id 1234",
		ShortDesc: "Mark an issue as fixed",
		LongDesc:  "Mark an issue as fixed",
		CommandRun: func() subcommands.CommandRun {
			c := &markAsFixedRun{}
			c.setFlags()
			return c
		},
	}
}

type markAsFixedRun struct {
	subcommands.CommandRunBase
	issueID int
}

func (c *markAsFixedRun) setFlags() {
	c.Flags.IntVar(&c.issueID, "issue-id", 0, "issue id")
}

func (c *markAsFixedRun) main(a subcommands.Application) error {
	issueTrackerClient, err := issuetracker.NewIssueTrackerFromLUCIContext()
	if err != nil {
		return err
	}
	issue, err := issueTrackerClient.GetIssue(c.issueID)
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
	updatedIssue, err := issueTrackerClient.ModifyIssue(request, c.issueID)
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

func (c *markAsFixedRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.main(a); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}
