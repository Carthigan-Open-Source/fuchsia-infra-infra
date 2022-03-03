// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"cloud.google.com/go/storage"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"google.golang.org/api/option"
)

const (
	// The size in bytes at which files will be read and written to GCS.
	chunkSize = 100 * 1024 * 1024
)

func cmdUpload(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "upload -source <local-path> -bucket <bucket> -dest <remote-path>",
		ShortDesc: "Upload files to Google Cloud Storage.",
		LongDesc:  "Upload files to Google Cloud Storage.",
		CommandRun: func() subcommands.CommandRun {
			c := &uploadCmd{}
			c.Init(authOpts)
			return c
		},
	}
}

type uploadCmd struct {
	commonFlags

	sourcePath string
	bucket     string
	destPath   string
	useGZIP    bool
}

func (c *uploadCmd) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.StringVar(&c.sourcePath, "source", "", "Path to an input file to upload.")
	c.Flags.StringVar(&c.bucket, "bucket", "", "Bucket to upload to.")
	c.Flags.StringVar(&c.destPath, "dest", "", "Destination of the upload within the bucket.")
	c.Flags.BoolVar(&c.useGZIP, "gzip", false, "Upload a gzipped version of the file.")
}

func (c *uploadCmd) parseArgs() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	if c.sourcePath == "" {
		return errors.New("-source is required")
	}
	if c.bucket == "" {
		return errors.New("-bucket is required")
	}
	if c.destPath == "" {
		return errors.New("-dest is required")
	}
	return nil
}

func (c *uploadCmd) Run(a subcommands.Application, _ []string, _ subcommands.Env) int {
	if err := c.parseArgs(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}
	return 0
}

func (c *uploadCmd) main() error {
	ctx := context.Background()

	authenticator := auth.NewAuthenticator(ctx, auth.OptionalLogin, c.parsedAuthOpts)
	tokenSource, err := authenticator.TokenSource()
	if err != nil {
		if err == auth.ErrLoginRequired {
			fmt.Fprintf(os.Stderr, "You need to login first by running:\n")
			fmt.Fprintf(os.Stderr, "  luci-auth login -scopes %q\n", strings.Join(c.parsedAuthOpts.Scopes, " "))
		}
		return err
	}

	client, err := storage.NewClient(ctx, option.WithTokenSource(tokenSource))
	if err != nil {
		return err
	}
	defer client.Close()

	bucket := client.Bucket(c.bucket)
	obj := bucket.Object(c.destPath)

	// Skip uploading if the file already exists. This behavior should probably
	// be made configurable with a -no-clobber flag.
	writer := obj.If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	defer writer.Close()

	writer.ChunkSize = chunkSize
	writer.ContentType = "application/octet-stream"

	f, err := os.Open(c.sourcePath)
	if err != nil {
		return err
	}
	defer f.Close()

	doUpload := func() error {
		_, err := io.Copy(writer, f)
		return err
	}
	if c.useGZIP {
		writer.ContentEncoding = "gzip"

		doUpload = func() error {
			gzw := gzip.NewWriter(writer)
			defer gzw.Close()
			if _, err := io.Copy(gzw, f); err != nil {
				return err
			}
			return gzw.Close()
		}
	}

	if err := doUpload(); err != nil {
		return fmt.Errorf("upload of %s failed: %w", c.destPath, err)
	}
	// The write operation is not complete until Close() is called so we need to
	// propagate errors from Close().
	if err := writer.Close(); err != nil {
		return fmt.Errorf("failed to close writer of %s: %w", c.destPath, err)
	}

	return nil
}
