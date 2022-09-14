// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"fmt"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

const tcbLongDesc = `
trigger-ci-builders or tcb for short triggers all available presubmit builders
for a CL that are required by postsubmit. Due to resource constraints we can't
run all builders on all changes by default, so this tool is for allowing
automated tooling or humans to specify which changes to run all builders for.
`

func cmdTriggerCIBuilders(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "tcb -config path/to/lucicfg -cl-link <link> -patchset 1",
		ShortDesc: "Trigger all presubmit builders for a project against a CL.",
		LongDesc:  tcbLongDesc,
		CommandRun: func() subcommands.CommandRun {
			c := &tcbCmd{}
			c.Init(authOpts)
			return c
		},
	}
}

type tcbCmd struct {
	commonFlags
	Change                     *buildbucketpb.GerritChange
	PresubmitBuilders          []*buildbucketpb.BuilderID
	RequiredPostsubmitBuilders []*buildbucketpb.BuilderID
}

func (c *tcbCmd) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
}

func (c *tcbCmd) parseArgs() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	return nil
}

func (c *tcbCmd) Run(a subcommands.Application, _ []string, _ subcommands.Env) int {
	if err := c.parseArgs(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *tcbCmd) main() error {
	return nil
}

func (c *tcbCmd) readPostsubmitBuildsForProject(project string) error {
	return nil
}
