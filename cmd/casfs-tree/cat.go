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

// maxCatBytes caps the size of an object cat writes to stdout (1 MiB).
const maxCatBytes = 1 << 20

func cmdCat() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "cat -url <url>",
		ShortDesc: "Write an object at a URL to stdout.",
		LongDesc: "Reads the object at -url (gs://<bucket>/<object> or file:///<path>) and writes its exact bytes to stdout. " +
			"Objects larger than 1 MiB are refused. If no object exists at -url, cat exits with code 3.",
		CommandRun: func() subcommands.CommandRun {
			c := &catRun{}
			c.initAuth()
			c.Flags.StringVar(&c.url, "url", "", "Object URL: gs://<bucket>/<object> or file:///<path>.")
			return c
		},
	}
}

type catRun struct {
	commonFlags

	url string
}

func (c *catRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "cat", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *catRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.url == "" {
		return errors.New("-url is required")
	}
	if err := rbetree.ValidateURL(c.url); err != nil {
		return fmt.Errorf("invalid -url: %w", err)
	}
	return nil
}

func (c *catRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
	raw, err := index.ReadLimit(ctx, c.url, maxCatBytes)
	if errors.Is(err, rbetree.ErrNotPublished) {
		return &exitError{code: exitNoUsableTree, err: fmt.Errorf("%s: %w", c.url, err)}
	}
	if err != nil {
		return err
	}
	_, err = a.GetOut().Write(raw)
	return err
}
