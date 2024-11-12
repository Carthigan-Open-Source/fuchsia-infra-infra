// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// This is a thin wrapper around the IssueTracker API. It's specifically intended
// for use by the tree-closer, which needs to open an issue for every time it closes
// the tree.
package main

import (
	"log"
	"os"

	"github.com/maruel/subcommands"
)

func getApplication() *subcommands.DefaultApplication {
	return &subcommands.DefaultApplication{
		Name:  "lkg",
		Title: "Tool to query a variety of last-known-good entities.",
		Commands: []*subcommands.Command{
			cmdNewIssue(),
			cmdMarkAsFixed(),
			subcommands.CmdHelp,
		},
	}
}

func main() {
	log.SetFlags(log.Lmicroseconds)
	app := getApplication()
	os.Exit(subcommands.Run(app, nil))
}
