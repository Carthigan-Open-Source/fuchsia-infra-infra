// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"log"
	"os"

	"github.com/maruel/subcommands"

	"go.chromium.org/luci/client/versioncli"
)

// version must be updated on functional changes (behavior, arguments, supported commands).
const version = "0.0.1"

func getApplication() *subcommands.DefaultApplication {
	return &subcommands.DefaultApplication{
		Name:  "gce_shared_cache",
		Title: "Client for performing GCE operations for zone level caching",
		Commands: []*subcommands.Command{
			cmdCleanup(),
			cmdCreateCacheEntry(),
			cmdMountCache(),
			cmdGetMountedDisk(),
			cmdPruneDiskPool(),
			cmdRecordDisk(),
			cmdDeleteOldCacheEntries(),
			cmdSweepOrphanedCacheDisks(),
			cmdGetValidSnapshotZones(),
			cmdGetLatestSnapshotZone(),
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
