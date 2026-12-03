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
		UsageLine: "materialize -dir <dest> {-digest <sha256>/<size> -rbe-instance <instance> | -key <key> -index <location> ...} [-eager <pattern> ...]",
		ShortDesc: "Materialize a tree from RBE CAS as casfs stubs.",
		LongDesc: "Fetches an RBETree manifest from RBE CAS and recreates it under -dir: files matching an -eager " +
			"pattern are downloaded, every other file becomes a 0-byte casfs.ari_size stub that casfs fetches on " +
			"first read. Use -eager '*' to download everything on a disk that is not casfs. With -key, the tree and " +
			"its RBE instance are the first ones published under the key, in the -index indexes in the order given, " +
			"whose tree is valid and has all its blobs in that instance's CAS; if there is none, materialize exits with code 3.",
		CommandRun: func() subcommands.CommandRun {
			c := &materializeRun{}
			c.initCommon()
			c.Flags.StringVar(&c.dir, "dir", "", "Destination directory.")
			c.Flags.StringVar(&c.digest, "digest", "", "RBE CAS digest of the tree (<sha256>/<size>).")
			c.Flags.StringVar(&c.key, "key", "", "Key to look the tree up by in the -index indexes, instead of -digest.")
			c.Flags.Var(&c.indexes, "index", "Tree index to look -key up in (gs://<bucket>[/<prefix>] or file:///<dir>; "+
				"repeatable, most trusted first).")
			c.Flags.Var(&c.eager, "eager", "Relative path or glob pattern of files to download instead of stubbing (repeatable). "+
				"Patterns without a slash match base names.")
			c.Flags.IntVar(&c.workers, "workers", rbetree.DefaultMaterializeWorkers, "Concurrent workers per phase.")
			c.Flags.BoolVar(&c.allowExternalSymlinks, "allow-external-symlinks", false, "Allow symlinks that resolve outside -dir.")
			c.Flags.StringVar(&c.clampMtime, "clamp-mtime", "", "Uniform mtime for everything created "+
				"(RFC3339Nano, unix-ns, @<sec>.<nsec>, or \"now\").")
			c.Flags.Var(&c.relocate, "relocate", "Path to replace the path that push -relocate recorded under the same name with, "+
				"in the files that contain it and in absolute symlink targets; every name the tree records must be given: "+relocateUsage)
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON materialize summary.")
			return c
		},
	}
}

type materializeRun struct {
	commonFlags

	dir                   string
	digest                string
	key                   string
	indexes               flagutil.RepeatedStringValue
	eager                 flagutil.RepeatedStringValue
	workers               int
	allowExternalSymlinks bool
	clampMtime            string
	relocate              relocateFlag
	jsonOutput            string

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
	if (c.key == "") == (c.digest == "") {
		return errors.New("exactly one of -key or -digest is required")
	}
	if c.digest != "" && (c.rbeInstance == "" || len(c.indexes) > 0) {
		return errors.New("-digest needs -rbe-instance and no -index")
	}
	if c.key != "" && (len(c.indexes) == 0 || c.rbeInstance != "") {
		return errors.New("-key needs -index and no -rbe-instance: the index records each tree's RBE instance")
	}
	var err error
	if c.digest != "" {
		if c.treeDigest, err = rbetree.ParseDigest(c.digest); err != nil {
			return fmt.Errorf("invalid -digest: %w", err)
		}
	} else if err := rbetree.ValidateKey(c.key); err != nil {
		return fmt.Errorf("invalid -key: %w", err)
	}
	c.clamp, err = parseClampMtime(c.clampMtime, time.Now())
	return err
}

func (c *materializeRun) main(ctx context.Context, a subcommands.Application) error {
	start := time.Now()
	opts := rbetree.MaterializeOptions{
		Workers:               c.workers,
		AllowExternalSymlinks: c.allowExternalSymlinks,
		ClampMtime:            c.clamp,
		Relocate:              c.relocate,
	}
	if app, ok := a.(*casfsTreeApp); ok {
		opts.SetXattr = app.setXattr
	}
	if len(c.eager) > 0 {
		eager := rbetree.PathMatcher(c.eager)
		opts.DirectDownload = func(rel string, _ rbetree.FileNode) bool { return eager(rel) }
	}
	done := func(tree *rbetree.Tree, summary materializeSummary) error {
		if c.jsonOutput != "" {
			summary.Directories, summary.Files, summary.Symlinks = tree.Counts()
			summary.FileBytes = fileBytes(tree.Root)
			if tree.Relocation != nil {
				summary.RelocationVars = tree.Relocation.Vars
				if pairs, _ := opts.Relocations(tree); len(pairs) > 0 { // Materialize already checked the error
					summary.RelocatedFiles = len(tree.Relocation.Files)
				}
			}
			summary.DurationSeconds = time.Since(start).Seconds()
			if err := writeJSON(c.jsonOutput, summary); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintln(a.GetOut(), summary.TreeDigest)
		return err
	}
	if c.key == "" {
		cas, err := c.openCAS(ctx, c.rbeInstance)
		if err != nil {
			return err
		}
		defer cas.Close()
		tree, err := rbetree.FetchAndMaterialize(ctx, cas, c.treeDigest, c.dir, opts)
		if err != nil {
			return err
		}
		return done(tree, materializeSummary{TreeDigest: c.treeDigest, RBEInstance: c.rbeInstance})
	}

	indexes, err := c.openIndexes(ctx, c.indexes)
	if err != nil {
		return err
	}
	defer closeIndexes(indexes)
	clients := map[string]*rbetree.SDKCASClient{}
	defer func() {
		for _, cas := range clients {
			cas.Close()
		}
	}()
	openCAS := func(ctx context.Context, instance string) (rbetree.CASClient, error) {
		if cas, ok := clients[instance]; ok {
			return cas, nil
		}
		cas, err := c.openCAS(ctx, instance)
		if err != nil {
			return nil, err
		}
		clients[instance] = cas
		return cas, nil
	}
	validate := rbetree.ValidateOptions{AllowExternalSymlinks: c.allowExternalSymlinks}
	entry, tree, skipped, err := rbetree.FetchTreeByKey(ctx, openCAS, indexes, c.key, validate)
	if err != nil {
		return err
	}
	for _, s := range skipped {
		fmt.Fprintf(a.GetErr(), "%s materialize: skipped %v\n", a.GetName(), s)
	}
	opts.Download = clients[entry.RBEInstance].DownloadFiles
	if err := rbetree.Materialize(ctx, c.dir, tree, opts); err != nil {
		return err
	}
	// FetchTreeByKey skips every index before the one it uses.
	return done(tree, materializeSummary{TreeDigest: entry.TreeDigest, Index: indexes[len(skipped)].String(), RBEInstance: entry.RBEInstance})
}

// materializeSummary is what -json-output writes.
type materializeSummary struct {
	TreeDigest      rbetree.Digest    `json:"tree_digest"`
	Index           string            `json:"index,omitempty"` // with -key, the index the tree came from
	RBEInstance     string            `json:"rbe_instance"`
	Directories     int               `json:"directories"`
	Files           int               `json:"files"`
	Symlinks        int               `json:"symlinks"`
	FileBytes       int64             `json:"file_bytes"`
	RelocationVars  map[string]string `json:"relocation_vars,omitempty"` // as the producer recorded them
	RelocatedFiles  int               `json:"relocated_files"`
	DurationSeconds float64           `json:"duration_seconds"`
}

func fileBytes(d rbetree.Directory) int64 {
	var n int64
	for _, f := range d.Files {
		n += f.Digest.SizeBytes
	}
	for _, sub := range d.Directories {
		n += fileBytes(sub)
	}
	return n
}
