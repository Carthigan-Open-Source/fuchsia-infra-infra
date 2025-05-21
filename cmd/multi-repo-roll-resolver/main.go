// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// package main is documented in README.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/client/authcli"
	"go.chromium.org/luci/common/api/gerrit"
	gitilesapi "go.chromium.org/luci/common/api/gitiles"
	"go.chromium.org/luci/hardcoded/chromeinfra"
)

type repo struct {
	remote *url.URL
	oldRev string
	newRev string
}

type flags struct {
	branch     string
	outputFile string
	authFlags  authcli.Flags
}

func parseArgs() (flags, []string) {
	var f flags
	flag.StringVar(&f.branch, "branch", "", "name of the branch this roller is rolling from")
	flag.StringVar(&f.outputFile, "json-output", "", "name of the file to JSON output to (default is stdout)")

	authOpts := chromeinfra.DefaultAuthOptions()
	authOpts.Scopes = []string{
		auth.OAuthScopeEmail,
		gitilesapi.OAuthScope,
		gerrit.OAuthScope,
	}
	f.authFlags.Register(flag.CommandLine, authOpts)

	flag.Parse()
	return f, flag.Args()
}

func mainImpl(ctx context.Context) error {
	flags, args := parseArgs()
	if len(args) < 1 {
		return errors.New("at least one command-line arg is required")
	}
	if flags.branch == "" {
		return errors.New("-branch is required")
	}

	authOpts, err := flags.authFlags.Options()
	if err != nil {
		return err
	}

	authClient, err := auth.NewAuthenticator(ctx, auth.OptionalLogin, authOpts).Client()
	if err != nil {
		return fmt.Errorf("failed to initialize auth client: %w", err)
	}

	var repos []repo
	for _, arg := range args {
		parts := strings.Split(arg, ",")
		if len(parts) != 3 {
			return fmt.Errorf("invalid arg %q", arg)
		}
		remote, oldRev, newRev := parts[0], parts[1], parts[2]
		remoteURL, err := url.Parse(remote)
		if err != nil {
			return err
		}
		repos = append(repos, repo{
			remote: remoteURL,
			oldRev: oldRev,
			newRev: newRev,
		})
	}

	gitilesClient := &realGitilesClient{authClient: authClient}
	gerritClient := &realGerritClient{authClient: authClient}

	out, err := resolve(ctx, repos, flags.branch, gitilesClient, gerritClient)
	if err != nil {
		return err
	}

	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if flags.outputFile == "" {
		_, err = fmt.Println(string(b))
		return err
	}

	return os.WriteFile(flags.outputFile, b, 0o600)
}

// parseFooter parses commit message footers case-insensitively. Only footers in
// the last paragraph of the commit message are respected.
func parseFooter(msg string, footer string) []string {
	footer = strings.ToLower(footer)
	var values []string

	lines := strings.Split(strings.TrimSpace(msg), "\n")
	// Iterate in reverse order so we can get only the last paragraph.
	slices.Reverse(lines)
	for _, line := range lines {
		// Break after we get to the start of the last paragraph.
		if strings.TrimSpace(line) == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), footer+":") {
			val := strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
			values = append(values, val)
		}
	}
	// Reverse the values so they correspond to the ordering in the commit
	// message.
	slices.Reverse(values)
	return values
}

func main() {
	if err := mainImpl(context.Background()); err != nil {
		fmt.Printf("error: %s\n", err)
		os.Exit(1)
	}
}
