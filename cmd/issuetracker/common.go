// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/client/authcli"
)

type commandRunBase struct {
	subcommands.CommandRunBase
	authFlags authcli.Flags
}

func (cmd *commandRunBase) SetFlags(authOpts auth.Options) {
	cmd.authFlags = authcli.Flags{}
	cmd.authFlags.Register(&cmd.Flags, authOpts)
}
