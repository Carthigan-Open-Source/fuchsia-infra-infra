// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.fuchsia.dev/infra/issuetracker"
)

func cmdNewIssue(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "new-issue -summary 'title' -description 'body' -component-id 1234",
		ShortDesc: "File a new issue",
		LongDesc:  "File a new issue",
		CommandRun: func() subcommands.CommandRun {
			c := &newIssueRun{}
			c.setFlags(authOpts)
			return c
		},
	}
}

type newIssueRun struct {
	commandRunBase
	summary     string
	description string
	componentID int
}

func (c *newIssueRun) setFlags(authOpts auth.Options) {
	c.commandRunBase.SetFlags(authOpts)
	c.Flags.StringVar(&c.summary, "summary", "", "title of the issue")
	c.Flags.StringVar(&c.description, "description", "", "issue body text")
	c.Flags.IntVar(&c.componentID, "component-id", 0, "component to file under")
}

func (c *newIssueRun) main(a subcommands.Application) error {
	ctx := context.Background()
	authOpts, err := c.authFlags.Options()
	if err != nil {
		return err
	}
	client, err := issuetracker.NewIssueTrackerClient(ctx, authOpts)
	if err != nil {
		return err
	}
	req := issuetracker.Issue{
		IssueState: issuetracker.IssueState{
			ComponentID: strconv.Itoa(c.componentID),
			Type:        "BUG",
			Status:      "NEW",
			Priority:    "P2",
			Severity:    "S2",
			Title:       c.summary,
			AccessLimit: issuetracker.AccessLimit{
				AccessLevel: "LIMIT_VIEW_TRUSTED",
			},
		},
		IssueComment: issuetracker.IssueComment{
			Comment:        c.description,
			FormattingMode: "MARKDOWN",
		},
	}

	resp, err := client.AddIssue(req)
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

func (c *newIssueRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.main(a); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}
