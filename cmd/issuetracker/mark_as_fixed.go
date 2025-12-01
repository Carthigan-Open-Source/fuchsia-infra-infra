// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.fuchsia.dev/infra/issuetracker"
)

func cmdMarkAsFixed(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "mark-as-fixed -issue-id 1234",
		ShortDesc: "Mark an issue as fixed",
		LongDesc:  "Mark an issue as fixed",
		CommandRun: func() subcommands.CommandRun {
			c := &markAsFixedRun{}
			c.setFlags(authOpts)
			return c
		},
	}
}

type markAsFixedRun struct {
	commandRunBase
	issueID int
}

func (c *markAsFixedRun) setFlags(authOpts auth.Options) {
	c.commandRunBase.SetFlags(authOpts)
	c.Flags.IntVar(&c.issueID, "issue-id", 0, "issue id")
}

func (c *markAsFixedRun) main(a subcommands.Application) error {
	ctx := context.Background()
	authOpts, err := c.authFlags.Options()
	if err != nil {
		return err
	}
	client, err := issuetracker.NewIssueTrackerClient(ctx, authOpts)
	if err != nil {
		return err
	}
	issue, err := client.GetIssue(c.issueID)
	if err != nil {
		return err
	}
	issueState := issue.IssueState
	issueState.Status = "FIXED"

	request := issuetracker.ModifyIssueRequest{
		AddMask: "status",
		Add:     issueState,
	}
	updatedIssue, err := client.ModifyIssue(request, c.issueID)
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
