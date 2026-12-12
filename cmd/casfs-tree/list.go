// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/rbetree"
)

func cmdList() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "list -url <URL prefix>",
		ShortDesc: "List the manifests under a URL prefix.",
		LongDesc: "Prints the URLs of the manifests whose URLs start with -url (gs://<bucket>/<prefix> or " +
			"file:///<prefix>), one per line, in lexical order.",
		CommandRun: func() subcommands.CommandRun {
			c := &listRun{}
			c.initAuth()
			c.Flags.StringVar(&c.url, "url", "", "URL prefix to list (gs://<bucket>/<prefix> or file:///<prefix>).")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write the URLs to as JSON.")
			return c
		},
	}
}

type listRun struct {
	commonFlags

	url        string
	jsonOutput string
}

func (c *listRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "list", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *listRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.url == "" {
		return errors.New("-url is required")
	}
	if err := rbetree.ValidatePrefixURL(c.url); err != nil {
		return fmt.Errorf("invalid -url: %w", err)
	}
	return nil
}

func (c *listRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
	urls, err := index.List(ctx, c.url)
	if err != nil {
		return err
	}
	if c.jsonOutput != "" {
		if err := writeJSON(c.jsonOutput, struct {
			URLs []string `json:"urls"`
		}{append([]string{}, urls...)}); err != nil { // [] rather than null when empty
			return err
		}
	}
	for _, u := range urls {
		if _, err := fmt.Fprintln(a.GetOut(), u); err != nil {
			return err
		}
	}
	return nil
}
