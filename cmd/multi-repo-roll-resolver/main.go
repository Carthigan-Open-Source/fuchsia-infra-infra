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
	"log"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/client/authcli"
	"go.chromium.org/luci/auth/scopes"
	"go.chromium.org/luci/hardcoded/chromeinfra"
)

type repo struct {
	remote    *url.URL
	rawRemote string
	oldRev    string
	newRev    string
}

func (r repo) outputRemote() string {
	if r.rawRemote != "" {
		return r.rawRemote
	}
	return r.remote.String()
}

func (r repo) project() string {
	return strings.Trim(r.remote.Path, "/")
}

func gerritHost(gitilesHost string) string {
	return strings.Replace(gitilesHost, ".", "-review.", 1)
}

type flags struct {
	branch          string
	destRepo        string
	destBranch      string
	outputFile      string
	errorOutputFile string
	authFlags       authcli.Flags
}

func parseArgs() (flags, []string) {
	var f flags
	flag.StringVar(&f.branch, "branch", "", "name of the branch this roller is rolling from")
	flag.StringVar(&f.destRepo, "dest-repo", "", "destination repository and revision in the form <remote>,<revision>")
	flag.StringVar(&f.destBranch, "dest-branch", "", "name of the branch in the destination repository (defaults to -branch)")
	flag.StringVar(&f.outputFile, "json-output", "", "name of the file to JSON output to (default is stdout)")
	flag.StringVar(&f.errorOutputFile, "error-output", "", "name of the file to write a human-readable error message to if rolls are blocked for too long")

	authOpts := chromeinfra.DefaultAuthOptions()
	authOpts.Scopes = []string{
		scopes.Email,
		scopes.Gerrit,
	}
	f.authFlags.Register(flag.CommandLine, authOpts)

	flag.Parse()
	return f, flag.Args()
}

// parseRemoteURL validates and canonicalizes a Gitiles HTTPS repository URL so
// host, project path, and remote string comparisons stay consistent even when
// callers pass `/a/`, trailing `/`, or `.git`.
func parseRemoteURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid remote URL %q: %w", raw, err)
	}
	if u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("remote URL %q must use https scheme and include a host", raw)
	}
	path := strings.TrimLeft(u.Path, "/")
	path = strings.TrimPrefix(path, "a/")
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.Trim(path, "/")
	if path == "" {
		return nil, fmt.Errorf("remote URL %q must include a repository path", raw)
	}
	return &url.URL{
		Scheme: "https",
		Host:   strings.ToLower(u.Host),
		Path:   "/" + path,
	}, nil
}

func parseCLIInputs(f flags, args []string) ([]repo, *destRepo, error) {
	if len(args) < 1 {
		return nil, nil, errors.New("at least one command-line arg is required")
	}
	if f.branch == "" {
		return nil, nil, errors.New("-branch is required")
	}
	if f.destBranch != "" && f.destRepo == "" {
		return nil, nil, errors.New("-dest-branch requires -dest-repo")
	}

	var repos []repo
	for _, arg := range args {
		parts := strings.Split(arg, ",")
		if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
			return nil, nil, fmt.Errorf("invalid arg %q", arg)
		}
		remote, oldRev, newRev := parts[0], parts[1], parts[2]
		remoteURL, err := parseRemoteURL(remote)
		if err != nil {
			return nil, nil, err
		}
		repos = append(repos, repo{
			remote:    remoteURL,
			rawRemote: remote,
			oldRev:    oldRev,
			newRev:    newRev,
		})
	}

	var dest *destRepo
	if f.destRepo != "" {
		remote, rev, ok := strings.Cut(f.destRepo, ",")
		if !ok || remote == "" || rev == "" || strings.Contains(rev, ",") {
			return nil, nil, fmt.Errorf("invalid -dest-repo %q: expected <remote>,<revision>", f.destRepo)
		}
		remoteURL, err := parseRemoteURL(remote)
		if err != nil {
			return nil, nil, err
		}
		dest = &destRepo{
			remote: remoteURL,
			rev:    rev,
			branch: f.destBranch,
		}
	}
	return repos, dest, nil
}

func mainImpl(ctx context.Context) error {
	flags, args := parseArgs()
	repos, dest, err := parseCLIInputs(flags, args)
	if err != nil {
		return err
	}

	authOpts, err := flags.authFlags.Options()
	if err != nil {
		return err
	}

	authClient, err := auth.NewAuthenticator(ctx, auth.OptionalLogin, authOpts).Client()
	if err != nil {
		return fmt.Errorf("failed to initialize auth client: %w", err)
	}

	gitilesClient := &realGitilesClient{authClient: authClient}
	gerritClient := &realGerritClient{authClient: authClient}

	out, blockedErr, err := resolve(ctx, repos, flags.branch, dest, time.Now(), gitilesClient, gerritClient)
	if err != nil {
		return err
	}

	if flags.errorOutputFile != "" {
		if err := os.WriteFile(flags.errorOutputFile, []byte(blockedErr), 0o600); err != nil {
			return err
		}
	} else if blockedErr != "" {
		log.Println(blockedErr)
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

// parseFooter parses commit message footers case-sensitively. Only footers in
// the last paragraph of the commit message are respected.
func parseFooter(msg string, footer string) []string {
	var values []string

	lines := strings.Split(strings.TrimSpace(msg), "\n")
	// Iterate in reverse order so we can get only the last paragraph.
	slices.Reverse(lines)
	for _, line := range lines {
		// Break after we get to the start of the last paragraph.
		if strings.TrimSpace(line) == "" {
			break
		}
		if strings.HasPrefix(line, footer+":") {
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
