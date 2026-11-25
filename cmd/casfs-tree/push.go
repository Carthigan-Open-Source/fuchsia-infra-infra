// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/flagutil"
	"go.fuchsia.dev/infra/rbetree"
)

func cmdPush() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "push -dir <path> -rbe-instance <instance> [-exclude <pattern> ...]",
		ShortDesc: "Snapshot a directory tree to RBE CAS and print its digest.",
		LongDesc: "Walks -dir (using casfs digest xattrs for files casfs has not hydrated), uploads missing " +
			"file contents and the RBETree manifest to RBE CAS, and prints the manifest's <sha256>/<size> digest.",
		CommandRun: func() subcommands.CommandRun {
			c := &pushRun{}
			c.initCommon()
			c.Flags.StringVar(&c.dir, "dir", "", "Directory to snapshot and upload.")
			c.Flags.Var(&c.excludes, "exclude", "Relative path or glob pattern to exclude from the snapshot (repeatable).")
			c.Flags.BoolVar(&c.compress, "compress", true, "Compress the RBETree manifest with zstd.")
			c.Flags.BoolVar(&c.allowExternalSymlinks, "allow-external-symlinks", false, "Allow symlinks that resolve outside -dir.")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON push summary.")
			return c
		},
	}
}

type pushRun struct {
	commonFlags

	dir                   string
	excludes              flagutil.RepeatedStringValue
	compress              bool
	allowExternalSymlinks bool
	jsonOutput            string
}

func (c *pushRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "push", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *pushRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.dir == "" {
		return errors.New("-dir is required")
	}
	if fi, err := os.Stat(c.dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("-dir %q is not a directory (%v)", c.dir, err)
	}
	return nil
}

func (c *pushRun) main(ctx context.Context, a subcommands.Application) error {
	cas, err := c.openCAS(ctx)
	if err != nil {
		return err
	}
	defer cas.Close()
	res, err := rbetree.Push(ctx, cas, c.dir, rbetree.PushOptions{
		BuildOptions: rbetree.BuildOptions{Excludes: c.excludes, AllowExternalSymlinks: c.allowExternalSymlinks},
		CompressZstd: c.compress,
	})
	if err != nil {
		return err
	}
	if c.jsonOutput != "" {
		raw, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(c.jsonOutput, append(raw, '\n'), 0o644); err != nil {
			return fmt.Errorf("write -json-output: %w", err)
		}
	}
	_, err = fmt.Fprintln(a.GetOut(), res.TreeDigest)
	return err
}
