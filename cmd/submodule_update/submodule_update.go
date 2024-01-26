// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// submodule_update handles basic operations to submodules, such as
// add, update, delete and move.
package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/google/subcommands"
)

// submodule_update is a subcommand that updates submodules and packages based on jiri manifests.
type submoduleUpdateCmd struct {
	baseCmd
	operation     string
	submodulePath string
	revision      string
}

func (*submoduleUpdateCmd) Name() string { return "submodule_update" }
func (*submoduleUpdateCmd) Synopsis() string {
	return "Check integration updates."
}
func (*submoduleUpdateCmd) Usage() string {
	return "Find what projects and packages changed"
}

func (p *submoduleUpdateCmd) SetFlags(f *flag.FlagSet) {
	p.baseCmd.SetFlags(f)
	f.StringVar(&p.operation, "operation", "", "to add, delete, update or move a submodule")
	f.StringVar(&p.submodulePath, "submodule_path", "", "path to submodule project")
	f.StringVar(&p.revision, "revision", "", "revision to update submodule")
}

func (p *submoduleUpdateCmd) Validate() error {
	if err := p.checkSuperproject(); err != nil {
		return err
	}
	return nil
}

func (p *submoduleUpdateCmd) Execute(_ context.Context, _ *flag.FlagSet, _ ...any) subcommands.ExitStatus {
	if err := p.Validate(); err != nil {
		fmt.Printf("error: %s\n", err)
		return subcommands.ExitFailure
	}
	fmt.Printf("%s %s to revision %s\n", p.operation, p.submodulePath, p.revision)
	return subcommands.ExitSuccess
}
