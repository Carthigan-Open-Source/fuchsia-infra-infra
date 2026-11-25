// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/flagutil"
	"go.fuchsia.dev/infra/rbetree"
)

func cmdMaterialize() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "materialize -dir <dest> -digest <sha256>/<size> -rbe-instance <instance> [-eager <pattern> ...]",
		ShortDesc: "Materialize a tree from RBE CAS as casfs stubs.",
		LongDesc: "Fetches an RBETree manifest from RBE CAS and recreates it under -dir: files matching an -eager " +
			"pattern are downloaded, every other file becomes a 0-byte casfs.ari_size stub that casfs fetches on " +
			"first read. Use -eager '*' to download everything on a disk that is not casfs.",
		CommandRun: func() subcommands.CommandRun {
			c := &materializeRun{}
			c.initCommon()
			c.Flags.StringVar(&c.dir, "dir", "", "Destination directory.")
			c.Flags.StringVar(&c.digest, "digest", "", "RBE CAS digest of the tree (<sha256>/<size>).")
			c.Flags.Var(&c.eager, "eager", "Relative path or glob pattern of files to download instead of stubbing (repeatable). "+
				"Patterns without a slash match base names.")
			c.Flags.IntVar(&c.workers, "workers", rbetree.DefaultMaterializeWorkers, "Concurrent workers per phase.")
			c.Flags.BoolVar(&c.allowExternalSymlinks, "allow-external-symlinks", false, "Allow symlinks that resolve outside -dir.")
			c.Flags.StringVar(&c.clampMtime, "clamp-mtime", "", "Uniform mtime for everything created "+
				"(RFC3339Nano, unix-ns, @<sec>.<nsec>, or \"now\").")
			return c
		},
	}
}

type materializeRun struct {
	commonFlags

	dir                   string
	digest                string
	eager                 flagutil.RepeatedStringValue
	workers               int
	allowExternalSymlinks bool
	clampMtime            string

	treeDigest rbetree.Digest
	clamp      *time.Time
}

func (c *materializeRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "materialize", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *materializeRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.dir == "" {
		return errors.New("-dir is required")
	}
	if c.workers <= 0 {
		return fmt.Errorf("-workers must be >= 1 (got %d)", c.workers)
	}
	var err error
	if c.treeDigest, err = rbetree.ParseDigest(c.digest); err != nil {
		return fmt.Errorf("invalid -digest: %w", err)
	}
	c.clamp, err = parseClampMtime(c.clampMtime, time.Now())
	return err
}

func (c *materializeRun) main(ctx context.Context, a subcommands.Application) error {
	cas, err := c.openCAS(ctx)
	if err != nil {
		return err
	}
	defer cas.Close()
	opts := rbetree.MaterializeOptions{
		Workers:               c.workers,
		AllowExternalSymlinks: c.allowExternalSymlinks,
		ClampMtime:            c.clamp,
	}
	if app, ok := a.(*casfsTreeApp); ok {
		opts.SetXattr = app.setXattr
	}
	if len(c.eager) > 0 {
		eager := rbetree.PathMatcher(c.eager)
		opts.DirectDownload = func(rel string, _ rbetree.FileNode) bool { return eager(rel) }
	}
	if _, err := rbetree.FetchAndMaterialize(ctx, cas, c.treeDigest, c.dir, opts); err != nil {
		return err
	}
	_, err = fmt.Fprintln(a.GetOut(), c.treeDigest)
	return err
}
