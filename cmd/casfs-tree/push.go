// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/flagutil"
	"go.fuchsia.dev/infra/rbetree"
)

func cmdPush() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "push -dir <path> -rbe-instance <instance> -url <url> [-url <url> ...] [-exclude <pattern> ...]",
		ShortDesc: "Snapshot a directory tree to RBE CAS and write its manifest to URLs.",
		LongDesc: "Walks -dir (using casfs digest xattrs for files casfs has not hydrated), uploads missing " +
			"file contents to the RBE CAS of -rbe-instance, writes a self-contained manifest of the tree (a zstd-compressed " +
			"RBETree protobuf recording -rbe-instance and the tree as a REAPI Tree) to every -url, and prints the " +
			"<sha256>/<size> digest of the tree's root directory.",
		CommandRun: func() subcommands.CommandRun {
			c := &pushRun{}
			c.initCommon()
			c.Flags.StringVar(&c.dir, "dir", "", "Directory to snapshot and upload.")
			c.Flags.Var(&c.urls, "url", "URL to write the manifest to: gs://<bucket>/<object> or file:///<path> (repeatable).")
			c.Flags.Var(&c.excludes, "exclude", "Relative path or glob pattern to exclude from the snapshot (repeatable).")
			c.Flags.BoolVar(&c.allowExternalSymlinks, "allow-external-symlinks", false, "Allow symlinks that resolve outside -dir.")
			c.Flags.BoolVar(&c.trustReproxyXattr, "trust-reproxy-xattr", false, "Trust valid user.fuchsia.rbe.digests.sha256 xattrs matching file size instead of hashing file contents (clean builds with all RBE outputs downloaded only).")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON push summary.")
			c.Flags.StringVar(&c.metadataFile, "metadata-file", "", "Optional path to a JSON object file to embed as manifest metadata (at most 1 MiB).")
			c.Flags.Var(&c.relocate, "relocate", "Path to record in the tree, under a name, with the files that contain it, "+
				"so that materialize -relocate can replace it. Only text files are relocated; push warns about "+
				"binary files that contain a path. Files whose digest comes from an xattr (such as RBE outputs) are "+
				"neither searched nor warned about. "+relocateUsage)
			c.Flags.Var(&c.relocatableExcludes, "relocatable-exclude", "Relative path or glob pattern of files not to search for "+
				"-relocate paths or warn about (repeatable).")
			return c
		},
	}
}

type pushRun struct {
	commonFlags

	dir                   string
	urls                  flagutil.RepeatedStringValue
	excludes              flagutil.RepeatedStringValue
	allowExternalSymlinks bool
	trustReproxyXattr     bool
	jsonOutput            string
	metadataFile          string
	relocate              relocateFlag
	relocatableExcludes   flagutil.RepeatedStringValue

	metadata map[string]any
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
	if len(c.urls) == 0 {
		return errors.New("at least one -url is required")
	}
	for _, u := range c.urls {
		if err := rbetree.ValidateURL(u); err != nil {
			return fmt.Errorf("invalid -url: %w", err)
		}
	}
	if len(c.relocatableExcludes) > 0 && len(c.relocate) == 0 {
		return errors.New("-relocatable-exclude needs -relocate")
	}
	if c.metadataFile != "" {
		var err error
		c.metadata, err = readMetadataFile(c.metadataFile)
		if err != nil {
			return fmt.Errorf("invalid -metadata-file: %w", err)
		}
	}
	return nil
}

func readMetadataFile(path string) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, rbetree.MaxMetadataBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > rbetree.MaxMetadataBytes {
		return nil, fmt.Errorf("file exceeds limit of %d bytes", rbetree.MaxMetadataBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, errors.New("expected a JSON object")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("unexpected trailing data after JSON object")
	}
	return obj, nil
}

func (c *pushRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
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
			RelocationVars:        c.relocate,
			RelocatableExcludes:   c.relocatableExcludes,
		},
		RBEInstance: c.rbeInstance,
		Metadata:    c.metadata,
	})
	if err != nil {
		return err
	}
	if len(res.RelocationSkipped) > 0 {
		fmt.Fprintf(a.GetErr(), "%s push: warning: %s\n", a.GetName(), skippedSummary(res.RelocationSkipped))
	}
	for _, u := range c.urls {
		replaced, err := index.Write(ctx, u, res.Manifest)
		if err != nil {
			return err
		}
		if replaced {
			fmt.Fprintf(a.GetErr(), "%s push: warning: replaced a different manifest at %s\n", a.GetName(), u)
		}
	}
	if c.jsonOutput != "" {
		if err := writeJSON(c.jsonOutput, pushSummary{PushResult: res, URLs: c.urls}); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(a.GetOut(), res.TreeDigest)
	return err
}

// pushSummary is what -json-output writes.
type pushSummary struct {
	*rbetree.PushResult
	URLs []string `json:"urls"`
}

// skippedSummary describes files that contain relocation paths but won't be
// relocated, naming the first few.
func skippedSummary(skipped []rbetree.RelocationSkip) string {
	const maxNamed = 5
	var named []string
	for i, s := range skipped {
		if i < maxNamed {
			named = append(named, s.Path)
		}
	}
	msg := fmt.Sprintf("%d binary files contain relocation paths but won't be rewritten: %s",
		len(skipped), strings.Join(named, ", "))
	if len(skipped) > maxNamed {
		msg += ", ...; see -json-output for all"
	}
	return msg
}
