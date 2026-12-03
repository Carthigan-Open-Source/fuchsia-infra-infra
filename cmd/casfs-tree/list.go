// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/maruel/subcommands"
)

func cmdList() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "list -index <location> [-prefix <key prefix>]",
		ShortDesc: "List the keys published in a tree index.",
		LongDesc:  "Prints the keys published in the -index tree index that start with -prefix, one per line, in lexical order.",
		CommandRun: func() subcommands.CommandRun {
			c := &listRun{}
			c.initAuth()
			c.Flags.StringVar(&c.index, "index", "", "Tree index to list (gs://<bucket>[/<prefix>] or file:///<dir>).")
			c.Flags.StringVar(&c.prefix, "prefix", "", "Only list keys that start with this string.")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write the keys to as JSON.")
			return c
		},
	}
}

type listRun struct {
	commonFlags

	index      string
	prefix     string
	jsonOutput string
}

func (c *listRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "list", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *listRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.index == "" {
		return errors.New("-index is required")
	}
	return nil
}

func (c *listRun) main(ctx context.Context, a subcommands.Application) error {
	indexes, err := c.openIndexes(ctx, []string{c.index})
	if err != nil {
		return err
	}
	defer closeIndexes(indexes)
	keys, err := indexes[0].List(ctx, c.prefix)
	if err != nil {
		return err
	}
	if c.jsonOutput != "" {
		if err := writeJSON(c.jsonOutput, struct {
			Keys []string `json:"keys"`
		}{append([]string{}, keys...)}); err != nil { // [] rather than null when empty
			return err
		}
	}
	for _, k := range keys {
		if _, err := fmt.Fprintln(a.GetOut(), k); err != nil {
			return err
		}
	}
	return nil
}
