// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"log"
	"os"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/client/versioncli"
)

const version = "0.0.1"

func getApplication() *subcommands.DefaultApplication {
	return &subcommands.DefaultApplication{
		Name:  "roller-configurator",
		Title: "Tool to maintain and deploy auto-roller definitions",
		Commands: []*subcommands.Command{
			cmdValidate(),
			cmdResolve(),
			versioncli.CmdVersion(version),
			subcommands.CmdHelp,
		},
	}
}

func main() {
	log.SetFlags(log.Lmicroseconds)
	app := getApplication()
	os.Exit(subcommands.Run(app, nil))
}
