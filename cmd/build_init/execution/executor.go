// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package execution

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"go.fuchsia.dev/tools/retry"
)

// Executor supports chaining subcommand execution and error handling.
type Executor struct {
	stdout io.Writer
	stderr io.Writer
	dir    string
}

// NewExecutor returns a new Executor that writes to stdout and stderr.
func NewExecutor(stdout, stderr io.Writer, dir string) *Executor {
	return &Executor{stdout: stdout, stderr: stderr, dir: dir}
}

// Exec runs the command at path with args.
func (e Executor) Exec(ctx context.Context, path string, args ...string) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = os.Environ()
	cmd.Stdout = e.stdout
	cmd.Stderr = e.stderr
	cmd.Dir = e.dir
	return cmd.Run()
}

// ExecAllWithRetries runs all given commands. Upon encountering an error after
// maxTries, execution stops and the error is returned. Returns an error if an element
// in cmds is empty.
func (e Executor) ExecAllWithRetries(ctx context.Context, cmds [][]string, maxTries int) error {
	for i, cmd := range cmds {
		if len(cmd) == 0 {
			return fmt.Errorf("forbidden empty list in cmds at position %d", i)
		}
		path, args := cmd[0], cmd[1:]
		// Retry each cmd with a 1m timeout per attempt, up to maxTries attempts.
		policy := retry.WithMaxRetries(&retry.ZeroBackoff{}, uint64(maxTries-1))
		prettyCmd := strings.Join(cmd, " ")
		if err := retry.Retry(ctx, policy, func() error {
			tctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			err := e.Exec(tctx, path, args...)
			if err != nil {
				io.WriteString(e.stdout, fmt.Sprintf("failed to exec cmd: %s; %v", prettyCmd, err))
			}
			return err
		}, nil); err != nil {
			return fmt.Errorf("failed to exec cmd: %s after %d attempts; %v", prettyCmd, maxTries, err)
		}
	}
	return nil
}
