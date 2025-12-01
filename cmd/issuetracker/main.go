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
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/client/authcli"
	"go.chromium.org/luci/hardcoded/chromeinfra"
	"go.fuchsia.dev/infra/issuetracker"
)

func getApplication(authOpts auth.Options) *subcommands.DefaultApplication {
	authOpts.Scopes = issuetracker.Scopes
	return &subcommands.DefaultApplication{
		Name:  "issuetracker",
		Title: "Tool to interact with the IssueTracker API.",
		Commands: []*subcommands.Command{
			cmdNewIssue(authOpts),
			cmdMarkAsFixed(authOpts),
			authcli.SubcommandInfo(authOpts, "whoami", false),
			authcli.SubcommandLogin(authOpts, "login", false),
			authcli.SubcommandLogout(authOpts, "logout", false),
			subcommands.CmdHelp,
		},
	}
}

func main() {
	log.SetFlags(log.Lmicroseconds)
	app := getApplication(chromeinfra.DefaultAuthOptions())
	os.Exit(subcommands.Run(app, nil))
}
