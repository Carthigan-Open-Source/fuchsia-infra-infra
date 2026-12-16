// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/rbetree"
)

func cmdPromote() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "promote -from <url> -to <url> -sha256 <hex>",
		ShortDesc: "Copy a staged manifest to its official URL after checking its digest.",
		LongDesc: "Reads the manifest at -from, checks that its SHA-256 is -sha256 (as the producer reported it) and that " +
			"it is a valid manifest, and writes exactly those bytes to -to only if nothing is there yet. If -to " +
			"already holds the same bytes, promote succeeds without writing; if it holds anything else, promote " +
			"fails. promote never reads RBE CAS, so it needs only read access to -from and create access to -to.",
		CommandRun: func() subcommands.CommandRun {
			c := &promoteRun{}
			c.initAuth()
			c.Flags.StringVar(&c.from, "from", "", "Staged manifest URL: gs://<bucket>/<object> or file:///<path>.")
			c.Flags.StringVar(&c.to, "to", "", "Official manifest URL to create.")
			c.Flags.StringVar(&c.sha256, "sha256", "", "Expected lowercase hex SHA-256 of the staged manifest.")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON summary.")
			return c
		},
	}
}

type promoteRun struct {
	commonFlags

	from, to, sha256, jsonOutput string
}

func (c *promoteRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "promote", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *promoteRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	for _, f := range []struct{ name, url string }{{"-from", c.from}, {"-to", c.to}} {
		if f.url == "" {
			return fmt.Errorf("%s is required", f.name)
		}
		if err := rbetree.ValidateURL(f.url); err != nil {
			return fmt.Errorf("invalid %s: %w", f.name, err)
		}
	}
	if c.from == c.to {
		return errors.New("-from and -to are the same URL")
	}
	if len(c.sha256) != 64 || strings.Trim(c.sha256, "0123456789abcdef") != "" {
		return fmt.Errorf("invalid -sha256 %q: want 64 lowercase hex characters", c.sha256)
	}
	return nil
}

func (c *promoteRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
	raw, err := index.Read(ctx, c.from)
	if err != nil {
		return fmt.Errorf("%s: %w", c.from, err)
	}
	if got := rbetree.SHA256Hex(raw); got != c.sha256 {
		return fmt.Errorf("%s has SHA-256 %s, want %s", c.from, got, c.sha256)
	}
	m, err := rbetree.UnmarshalManifest(raw, rbetree.ValidateOptions{AllowExternalSymlinks: true})
	if err != nil {
		return fmt.Errorf("%s: %w", c.from, err)
	}
	created, err := index.Create(ctx, c.to, raw)
	if err != nil {
		return err
	}
	if c.jsonOutput != "" {
		treeDigest, err := rbetree.RootDigest(m.Tree)
		if err != nil {
			return err
		}
		if err := writeJSON(c.jsonOutput, promoteSummary{
			From: c.from, To: c.to, SHA256: c.sha256, Bytes: len(raw),
			RBEInstance: m.RBEInstance, TreeDigest: treeDigest, Created: created,
			Metadata: m.Metadata,
		}); err != nil {
			return err
		}
	}
	if !created {
		fmt.Fprintf(a.GetErr(), "%s promote: %s already holds this manifest\n", a.GetName(), c.to)
	}
	_, err = fmt.Fprintln(a.GetOut(), c.to)
	return err
}

// promoteSummary is what -json-output writes.
type promoteSummary struct {
	From        string         `json:"from"`
	To          string         `json:"to"`
	SHA256      string         `json:"sha256"`
	Bytes       int            `json:"bytes"`
	RBEInstance string         `json:"rbe_instance"`
	TreeDigest  rbetree.Digest `json:"tree_digest"`
	Created     bool           `json:"created"` // false if -to already held the manifest
	Metadata    map[string]any `json:"metadata,omitempty"`
}
