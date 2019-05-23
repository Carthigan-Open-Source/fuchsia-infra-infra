// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package executable

import (
	"os"
	"os/exec"
)

// Executable runs some command-line tool.
type Executable string

// RunAll Executes each of cmds, stopping after the first error.
func (e Executable) RunAll(cmds ...[]string) error {
	for _, cmd := range cmds {
		if err := e.Run(cmd...); err != nil {
			return err
		}
	}
	return nil
}

// Run Executes with the given args.
func (e Executable) Run(args ...string) error {
	path := string(e)
	cmd := exec.Cmd{
		Path: path, // This should be given as an input arg.
		Args: append([]string{path}, args...),
		Env:  os.Environ(),
		// Don't write to stdout. When this becomes the first subcommand to run under LUCI
		// that will interfere with build.proto output.
		Stdout: os.Stderr,
		Stderr: os.Stderr,
	}
	return cmd.Run()
}
