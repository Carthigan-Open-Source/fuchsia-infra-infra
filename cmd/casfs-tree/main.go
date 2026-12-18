// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// casfs-tree snapshots directory trees to RBE CAS and materializes them onto
// casfs mounts. See README.md in this directory.
package main

import (
	"io"
	"log"
	"os"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/client/versioncli"
)

// version must be updated on functional changes (behavior, arguments, supported commands).
const version = "0.9.0"

type casfsTreeApp struct {
	*subcommands.DefaultApplication
	out, errOut io.Writer
	setXattr    func(path, attr string, data []byte) error // for tests
	gcsEndpoint string                                     // for tests
}

func (a *casfsTreeApp) GetOut() io.Writer {
	if a.out != nil {
		return a.out
	}
	return a.DefaultApplication.GetOut()
}

func (a *casfsTreeApp) GetErr() io.Writer {
	if a.errOut != nil {
		return a.errOut
	}
	return a.DefaultApplication.GetErr()
}

func getApplication() *casfsTreeApp {
	return &casfsTreeApp{
		DefaultApplication: &subcommands.DefaultApplication{
			Name:  "casfs-tree",
			Title: "Snapshots directory trees to RBE CAS and materializes them onto casfs mounts.",
			Commands: []*subcommands.Command{
				cmdPush(),
				cmdImportCIPD(),
				cmdMaterialize(),
				cmdList(),
				cmdCat(),
				cmdInspect(),
				cmdPromote(),
				versioncli.CmdVersion(version),
				subcommands.CmdHelp,
			},
		},
	}
}

func main() {
	log.SetFlags(log.Lmicroseconds)
	os.Exit(subcommands.Run(getApplication(), nil))
}
