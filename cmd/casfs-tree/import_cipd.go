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

func cmdImportCIPD() *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "import-cipd -cipd-package <pkg> -cipd-instance-id <id> -rbe-instance <instance> -url <url> [-verify-cas]",
		ShortDesc: "Import the tree of a CIPD package instance into RBE CAS and a manifest URL.",
		LongDesc: "Fetches the CIPD package instance (or reads -cipd-archive), verifies it against -cipd-instance-id " +
			"and -cipd-package, uploads the files the RBE CAS of -rbe-instance is missing straight from the archive, " +
			"then creates the manifest of the tree CIPD would deploy at -url and prints the <sha256>/<size> digest of " +
			"its root directory. If -url already holds a manifest, import-cipd leaves it as is and only checks that " +
			"it is valid for -rbe-instance; with -verify-cas it also re-uploads any of its files that CAS has " +
			"evicted, after checking that the package still has the same tree.",
		CommandRun: func() subcommands.CommandRun {
			c := &importCIPDRun{}
			c.initCommon()
			c.Flags.StringVar(&c.pkg, "cipd-package", "", "CIPD package name.")
			c.Flags.StringVar(&c.instanceID, "cipd-instance-id", "", "CIPD instance ID.")
			c.Flags.StringVar(&c.url, "url", "", "URL to create the manifest at: gs://<bucket>/<object> or file:///<path>.")
			c.Flags.StringVar(&c.archive, "cipd-archive", "", "Optional local copy of the .cipd archive, instead of fetching it.")
			c.Flags.StringVar(&c.cipdService, "cipd-service", rbetree.DefaultCIPDServiceURL, "CIPD backend URL.")
			c.Flags.BoolVar(&c.verifyCAS, "verify-cas", false, "If -url already holds a manifest, re-upload any of its files that RBE CAS is missing.")
			c.Flags.StringVar(&c.jsonOutput, "json-output", "", "Optional file path to write a JSON summary.")
			return c
		},
	}
}

type importCIPDRun struct {
	commonFlags

	pkg, instanceID string
	url             string
	archive         string
	cipdService     string
	verifyCAS       bool
	jsonOutput      string
}

func (c *importCIPDRun) Run(a subcommands.Application, args []string, _ subcommands.Env) int {
	return run(a, "import-cipd", func() error { return c.parseArgs(args) }, func(ctx context.Context) error { return c.main(ctx, a) })
}

func (c *importCIPDRun) parseArgs(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected positional arguments: %v", args)
	}
	switch {
	case c.pkg == "":
		return errors.New("-cipd-package is required")
	case c.instanceID == "":
		return errors.New("-cipd-instance-id is required")
	case c.rbeInstance == "":
		return errors.New("-rbe-instance is required")
	case c.url == "":
		return errors.New("-url is required")
	}
	if err := rbetree.ValidateURL(c.url); err != nil {
		return fmt.Errorf("invalid -url: %w", err)
	}
	return nil
}

func (c *importCIPDRun) main(ctx context.Context, a subcommands.Application) error {
	index := c.openIndex(a)
	defer index.Close()
	cas, err := c.openCAS(ctx, c.rbeInstance)
	if err != nil {
		return err
	}
	defer cas.Close()
	res, err := rbetree.ImportCIPD(ctx, cas, index, rbetree.ImportCIPDOptions{
		Package:     c.pkg,
		InstanceID:  c.instanceID,
		RBEInstance: c.rbeInstance,
		URL:         c.url,
		ArchivePath: c.archive,
		CIPD: rbetree.CIPDOptions{
			ServiceURL:   c.cipdService,
			Auth:         authOptions(),
			CredFile:     c.credFile,
			ActAsAccount: c.actAsAccount,
			NoAuth:       c.insecure,
		},
		VerifyCAS: c.verifyCAS,
	})
	if err != nil {
		return err
	}
	if c.jsonOutput != "" {
		if err := writeJSON(c.jsonOutput, importCIPDSummary{ImportCIPDResult: res, Package: c.pkg, InstanceID: c.instanceID, URL: c.url, RBEInstance: c.rbeInstance}); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(a.GetOut(), res.TreeDigest)
	return err
}

// importCIPDSummary is what -json-output writes.
type importCIPDSummary struct {
	*rbetree.ImportCIPDResult
	Package     string `json:"cipd_package"`
	InstanceID  string `json:"cipd_instance_id"`
	URL         string `json:"url"`
	RBEInstance string `json:"rbe_instance"`
}
