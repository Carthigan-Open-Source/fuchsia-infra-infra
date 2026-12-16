// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/maruel/subcommands"
	"google.golang.org/protobuf/encoding/protojson"

	"go.fuchsia.dev/infra/rbetree"
)

func cmdInspect() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "inspect -url <url> [-metadata-only]",
		ShortDesc: "Print a manifest (or just its metadata) as JSON.",
		LongDesc: "Reads the manifest at -url and prints its RBETree message as protobuf JSON, for debugging. " +
			"With -metadata-only, prints only the manifest's metadata JSON object ({} if absent), without the tree.",
		CommandRun: func() subcommands.CommandRun {
			c := &inspectRun{}
			c.initAuth()
			c.Flags.StringVar(&c.url, "url", "", "Manifest URL: gs://<bucket>/<object> or file:///<path>.")
			c.Flags.BoolVar(&c.metadataOnly, "metadata-only", false, "Print only the manifest's metadata JSON object ({} if absent), without the tree.")
			return c
		},
	}
}

type inspectRun struct {
	commonFlags

	url          string
	metadataOnly bool
}

func (c *inspectRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "inspect", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *inspectRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	if c.url == "" {
		return errors.New("-url is required")
	}
	return rbetree.ValidateURL(c.url)
}

func (c *inspectRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
	raw, err := index.Read(ctx, c.url)
	if err != nil {
		return err
	}
	msg, err := rbetree.DecodeManifestProto(raw)
	if err != nil {
		return err
	}
	if c.metadataOnly {
		meta := map[string]any{}
		if md := msg.GetMetadata(); md != nil && len(md.GetFields()) > 0 {
			meta = md.AsMap()
		}
		out, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(a.GetOut(), string(out))
		return err
	}
	out, err := protojson.MarshalOptions{Multiline: true}.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(a.GetOut(), string(out))
	return err
}
