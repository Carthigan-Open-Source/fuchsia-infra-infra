// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/credhelperpb"
	"go.chromium.org/luci/hardcoded/chromeinfra"

	"go.fuchsia.dev/infra/rbetree"
)

type commonFlags struct {
	subcommands.CommandRunBase

	rbeInstance  string
	rbeService   string
	credFile     string
	actAsAccount string
	insecure     bool
}

func (c *commonFlags) initCommon() {
	c.Flags.StringVar(&c.rbeInstance, "rbe-instance", "", "REAPI v2 instance name of the CAS that holds the tree.")
	c.initService()
}

// initService registers -rbe-service and the credential flags, for commands
// that take the RBE instance from a manifest.
func (c *commonFlags) initService() {
	c.Flags.StringVar(&c.rbeService, "rbe-service", rbetree.DefaultRBEService, "RBE gRPC service host:port.")
	c.initAuth()
}

// initAuth registers the credential flags, which apply to manifest URLs as well as RBE CAS.
func (c *commonFlags) initAuth() {
	c.Flags.StringVar(&c.credFile, "cred-file", "", "Optional service-account JSON credentials file for RBE CAS.")
	c.Flags.StringVar(&c.actAsAccount, "act-as-account", "", "Optional service account email to impersonate for RBE CAS RPCs.")
	c.Flags.BoolVar(&c.insecure, "insecure", false, "Connect to RBE CAS without TLS or authentication (testing only).")
}

func (c *commonFlags) openCAS(ctx context.Context, instance string) (*rbetree.SDKCASClient, error) {
	return rbetree.NewCASClient(ctx, rbetree.CASClientOptions{
		InstanceName: instance,
		ServiceAddr:  strings.TrimPrefix(c.rbeService, "https://"),
		Auth:         authOptions(),
		CredFile:     c.credFile,
		ActAsAccount: c.actAsAccount,
		NoSecurity:   c.insecure,
	})
}

// openIndex returns an Index that reads and writes manifest URLs with the same
// credentials as RBE CAS.
func (c *commonFlags) openIndex(a subcommands.Application) *rbetree.Index {
	opts := rbetree.IndexOptions{
		Auth:         authOptions(),
		CredFile:     c.credFile,
		ActAsAccount: c.actAsAccount,
		NoAuth:       c.insecure,
	}
	if app, ok := a.(*casfsTreeApp); ok {
		opts.GCSEndpoint = app.gcsEndpoint
	}
	return rbetree.OpenIndex(opts)
}

// defaultCredentialHelper is the gLinux SSO credential helper. /etc/profile.d
// points LUCI_AUTH_CREDENTIAL_HELPER at it in login shells on workstations,
// Cloudtops and capsules, but Bazel actions (strict action env), cron jobs and
// non-login shells don't get that variable.
var defaultCredentialHelper = "/usr/bin/sso-cred-helper"

// authOptions returns the chrome-infra auth defaults, using
// defaultCredentialHelper when LUCI_AUTH_CREDENTIAL_HELPER is unset and the
// helper is installed. A LUCI_CONTEXT or a -cred-file still takes precedence.
func authOptions() auth.Options {
	opts := chromeinfra.DefaultAuthOptions()
	if os.Getenv(auth.LuciAuthCredentialHelperEnvvar) != "" {
		return opts
	}
	if fi, err := os.Stat(defaultCredentialHelper); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
		opts.CredentialHelper = &credhelperpb.Config{
			Exec:                   defaultCredentialHelper,
			Protocol:               credhelperpb.Protocol_RECLIENT,
			DynamicOauthScopesFlag: "-scopes",
			CacheTokensOnDisk:      true,
		}
	}
	return opts
}

// run parses flags with parse, then runs main with a context canceled on SIGINT or
// SIGTERM, and reports errors as "<app> <cmd>: <err>".
func run(a subcommands.Application, name string, parse func() error, main func(context.Context) error) int {
	err := parse()
	if err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err = main(ctx)
	}
	if err != nil {
		fmt.Fprintf(a.GetErr(), "%s %s: %v\n", a.GetName(), name, err)
		var ee *exitError
		if errors.As(err, &ee) {
			return ee.code
		}
		if errors.Is(err, rbetree.ErrNoUsableTree) {
			return exitNoUsableTree
		}
		return 1
	}
	return 0
}

// exitError carries a specific process exit code through run.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// exitNoUsableTree is the exit code when no -url has a usable tree (or when cat
// finds no object at -url), so callers can fall back without parsing stderr.
const exitNoUsableTree = 3

// writeJSON writes v to path as indented JSON.
func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("write -json-output: %w", err)
	}
	return nil
}

// parseClampMtime parses "", "now", RFC3339Nano, "@<sec>.<nsec>", or integer Unix nanoseconds.
func parseClampMtime(raw string, now time.Time) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	var t time.Time
	if s == "now" {
		t = now
	} else if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		t = ts
	} else if rest, ok := strings.CutPrefix(s, "@"); ok {
		secStr, nsecStr, _ := strings.Cut(rest, ".")
		sec, err := strconv.ParseInt(secStr, 10, 64)
		if err != nil || len(nsecStr) > 9 {
			return nil, fmt.Errorf("invalid -clamp-mtime %q", raw)
		}
		var nsec int64
		if nsecStr != "" {
			if nsec, err = strconv.ParseInt(nsecStr+strings.Repeat("0", 9-len(nsecStr)), 10, 64); err != nil {
				return nil, fmt.Errorf("invalid -clamp-mtime %q: %w", raw, err)
			}
		}
		t = time.Unix(sec, nsec)
	} else if ns, err := strconv.ParseInt(s, 10, 64); err == nil {
		t = time.Unix(0, ns)
	} else {
		return nil, fmt.Errorf("invalid -clamp-mtime %q: want RFC3339Nano, unix-ns, @<sec>.<nsec>, or \"now\"", raw)
	}
	t = t.UTC()
	return &t, nil
}

// relocateFlag collects repeated -relocate NAME[=VALUE] flags. A bare NAME takes
// its value from the environment variable of that name.
type relocateFlag map[string]string

func (r *relocateFlag) String() string { return fmt.Sprint(map[string]string(*r)) }

func (r *relocateFlag) Set(s string) error {
	name, value, explicit := strings.Cut(s, "=")
	if !explicit {
		value = os.Getenv(name)
		if value == "" {
			return fmt.Errorf("-relocate %s: $%s is not set", name, name)
		}
	}
	if filepath.IsAbs(value) {
		value = filepath.ToSlash(filepath.Clean(value))
	}
	if err := rbetree.ValidateRelocationVar(name, value); err != nil {
		return err
	}
	if _, dup := (*r)[name]; dup {
		return fmt.Errorf("-relocate %s given twice", name)
	}
	if *r == nil {
		*r = relocateFlag{}
	}
	(*r)[name] = value
	return nil
}

const relocateUsage = "NAME=<absolute path>, or NAME to use $NAME (repeatable)."
