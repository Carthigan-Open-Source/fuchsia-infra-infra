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
		UsageLine: "materialize -dir <dest> -url <url> [-url <url> ...] [-eager <pattern> ...]",
		ShortDesc: "Materialize a tree from its manifest as casfs stubs.",
		LongDesc: "Reads the manifest at the first -url, in the order given (most trusted first), that exists, is valid, " +
			"and whose file blobs are all in the CAS of the RBE instance it records, and recreates the tree under -dir: " +
			"files matching an -eager pattern are downloaded, every other file becomes a 0-byte casfs.ari_size stub that " +
			"casfs fetches on first read. Use -eager '*' to download everything on a disk that is not casfs. With " +
			"-manifest-sha256 (requiring a single -url), the exact manifest bytes must match that SHA-256 digest. If no -url " +
			"has a usable tree, materialize exits with code 3.",
		CommandRun: func() subcommands.CommandRun {
			c := &materializeRun{}
			c.initService()
			c.Flags.StringVar(&c.dir, "dir", "", "Destination directory.")
			c.Flags.Var(&c.urls, "url", "Manifest URL: gs://<bucket>/<object> or file:///<path> (repeatable, most trusted first).")
			c.Flags.StringVar(&c.manifestSHA256, "manifest-sha256", "", "Expected 64-character lowercase hex SHA-256 of the manifest bytes "+
				"(only valid with a single -url; a mismatch treats the URL as unusable and exits with code 3).")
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
	urls                  flagutil.RepeatedStringValue
	manifestSHA256        string
	eager                 flagutil.RepeatedStringValue
	workers               int
	allowExternalSymlinks bool
	clampMtime            string
	relocate              relocateFlag
	jsonOutput            string

	clamp *time.Time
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
	if len(c.urls) == 0 {
		return errors.New("at least one -url is required")
	}
	for _, u := range c.urls {
		if err := rbetree.ValidateURL(u); err != nil {
			return fmt.Errorf("invalid -url: %w", err)
		}
	}
	if c.manifestSHA256 != "" {
		if err := rbetree.ValidateSHA256Hex(c.manifestSHA256); err != nil {
			return fmt.Errorf("invalid -manifest-sha256: %w", err)
		}
		if len(c.urls) != 1 {
			return errors.New("-manifest-sha256 requires exactly one -url")
		}
	}
	var err error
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
		ManifestSHA256:        c.manifestSHA256,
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
	index := c.openIndex(a)
	defer index.Close()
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
	url, m, skipped, err := rbetree.FetchAndMaterializeManifest(ctx, openCAS, index, c.urls, c.dir, opts)
	for _, s := range skipped {
		fmt.Fprintf(a.GetErr(), "%s materialize: skipped %v\n", a.GetName(), s)
	}
	if err != nil {
		return err
	}
	treeDigest, err := rbetree.RootDigest(m.Tree)
	if err != nil {
		return err
	}
	return done(m.Tree, materializeSummary{
		TreeDigest:  treeDigest,
		URL:         url,
		RBEInstance: m.RBEInstance,
		Metadata:    m.Metadata,
	})
}

// materializeSummary is what -json-output writes.
type materializeSummary struct {
	TreeDigest      rbetree.Digest    `json:"tree_digest"`
	URL             string            `json:"url"` // the -url the tree came from
	RBEInstance     string            `json:"rbe_instance"`
	Directories     int               `json:"directories"`
	Files           int               `json:"files"`
	Symlinks        int               `json:"symlinks"`
	FileBytes       int64             `json:"file_bytes"`
	RelocationVars  map[string]string `json:"relocation_vars,omitempty"` // as the producer recorded them
	RelocatedFiles  int               `json:"relocated_files"`
	Metadata        map[string]any    `json:"metadata,omitempty"`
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
