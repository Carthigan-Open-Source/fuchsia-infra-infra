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
		UsageLine: "push -dir <path> -rbe-instance <instance> [-index <location> -key <key> ...] [-exclude <pattern> ...]",
		ShortDesc: "Snapshot a directory tree to RBE CAS and print its digest.",
		LongDesc: "Walks -dir (using casfs digest xattrs for files casfs has not hydrated), uploads missing " +
			"file contents and the RBETree manifest to RBE CAS, publishes the manifest's digest and -rbe-instance under each -key " +
			"in the -index tree index, and prints the manifest's <sha256>/<size> digest.",
		CommandRun: func() subcommands.CommandRun {
			c := &pushRun{}
			c.initCommon()
			c.Flags.StringVar(&c.dir, "dir", "", "Directory to snapshot and upload.")
			c.Flags.StringVar(&c.index, "index", "", "Tree index to publish -key entries in (gs://<bucket>[/<prefix>] or file:///<dir>).")
			c.Flags.Var(&c.keys, "key", "Key to publish the tree under in -index (repeatable).")
			c.Flags.Var(&c.excludes, "exclude", "Relative path or glob pattern to exclude from the snapshot (repeatable).")
			c.Flags.BoolVar(&c.compress, "compress", true, "Compress the RBETree manifest with zstd.")
			c.Flags.BoolVar(&c.allowExternalSymlinks, "allow-external-symlinks", false, "Allow symlinks that resolve outside -dir.")
			c.Flags.BoolVar(&c.trustReproxyXattr, "trust-reproxy-xattr", false, "Trust valid user.fuchsia.rbe.digests.sha256 xattrs matching file size instead of hashing file contents (clean builds with all RBE outputs downloaded only).")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON push summary.")
			return c
		},
	}
}

type pushRun struct {
	commonFlags

	dir                   string
	index                 string
	keys                  flagutil.RepeatedStringValue
	excludes              flagutil.RepeatedStringValue
	compress              bool
	allowExternalSymlinks bool
	trustReproxyXattr     bool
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
	if c.rbeInstance == "" {
		return errors.New("-rbe-instance is required")
	}
	if (len(c.keys) > 0) != (c.index != "") {
		return errors.New("-key and -index must be given together")
	}
	for _, key := range c.keys {
		if err := rbetree.ValidateKey(key); err != nil {
			return fmt.Errorf("invalid -key: %w", err)
		}
	}
	return nil
}

func (c *pushRun) main(ctx context.Context, a subcommands.Application) error {
	var index rbetree.TreeIndex
	if c.index != "" {
		indexes, err := c.openIndexes(ctx, []string{c.index})
		if err != nil {
			return err
		}
		defer closeIndexes(indexes)
		index = indexes[0]
	}
	cas, err := c.openCAS(ctx, c.rbeInstance)
	if err != nil {
		return err
	}
	defer cas.Close()
	res, err := rbetree.Push(ctx, cas, c.dir, rbetree.PushOptions{
		BuildOptions: rbetree.BuildOptions{
			Excludes:              c.excludes,
			AllowExternalSymlinks: c.allowExternalSymlinks,
			TrustReproxyXattr:     c.trustReproxyXattr,
		},
		CompressZstd: c.compress,
	})
	if err != nil {
		return err
	}
	entry := rbetree.IndexEntry{TreeDigest: res.TreeDigest, RBEInstance: c.rbeInstance}
	for _, key := range c.keys {
		previous, err := index.Publish(ctx, key, entry)
		if err != nil {
			return err
		}
		if previous != (rbetree.IndexEntry{}) && previous != entry {
			fmt.Fprintf(a.GetErr(), "%s push: warning: %q in %s was %s, now %s\n", a.GetName(), key, index, previous, entry)
		}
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
