// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/pprof"
	"strconv"
	"strings"
	"syscall"

	"cloud.google.com/go/bigquery"
	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/logging"
	"go.chromium.org/luci/common/logging/gologger"
	"go.chromium.org/luci/common/proto/git"
	"go.chromium.org/luci/grpc/prpc"
	resultpb "go.chromium.org/luci/resultdb/proto/v1"
	"go.fuchsia.dev/infra/gitiles"
	"google.golang.org/api/option"
)

func cmdCulprit(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "culprit [build ids]",
		ShortDesc: "Find culprit changes for CI breakages",
		LongDesc:  "Find culprit changes for CI breakages",
		CommandRun: func() subcommands.CommandRun {
			c := &culpritCmd{}
			c.Init(authOpts)
			return c
		},
	}
}

type culpritCmd struct {
	commonFlags
	buildIDs []int64

	bqClient      *bigquery.Client
	bbClient      buildbucketpb.BuildsClient
	rdbClient     resultpb.ResultDBClient
	gitilesClient interface {
		Log(ctx context.Context, committish string, numCommits int32) ([]*git.Commit, error)
	}
}

func (c *culpritCmd) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
}

func (c *culpritCmd) parseArgs() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	// First positional argument is the subcommand name.
	if flag.NArg() < 2 {
		flag.Usage()
		return fmt.Errorf("One or more positional arguments are required")
	}

	rawBuildIDs := flag.Args()[1:]
	for _, rawBuildID := range rawBuildIDs {
		buildID, err := strconv.ParseInt(strings.TrimPrefix(rawBuildID, "b"), 10, 64)
		if err != nil {
			return fmt.Errorf("positional build ID must be an integer or a valid build URL")
		}
		c.buildIDs = append(c.buildIDs, buildID)
	}
	return nil
}

func (c *culpritCmd) Run(a subcommands.Application, _ []string, _ subcommands.Env) int {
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

func (c *culpritCmd) main() error {
	ctx := gologger.StdConfig.Use(context.Background())
	logging.SetLevel(ctx, logging.Debug)

	// Print goroutine stack trace to stderr after a Ctrl-C. This is helpful for
	// debugging deadlocks and slow operations.
	go func() {
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer cancel()
		<-ctx.Done()
		pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
	}()

	if err := c.initClients(ctx); err != nil {
		return err
	}

	fmt.Printf("Got build IDs: %d\n", c.buildIDs)

	return nil
}

func (c *culpritCmd) initClients(ctx context.Context) error {
	authenticator := auth.NewAuthenticator(ctx, auth.OptionalLogin, c.parsedAuthOpts)
	tokenSource, err := authenticator.TokenSource()
	if err != nil {
		if err == auth.ErrLoginRequired {
			fmt.Fprintf(os.Stderr, "You need to login first by running:\n")
			fmt.Fprintf(os.Stderr, "  luci-auth login -scopes %q\n", strings.Join(c.parsedAuthOpts.Scopes, " "))
		}
		return err
	}

	c.bqClient, err = bigquery.NewClient(ctx, "fuchsia-infra", option.WithTokenSource(tokenSource))
	if err != nil {
		return err
	}

	authClient, err := authenticator.Client()
	if err != nil {
		return fmt.Errorf("failed to initialize auth client: %w", err)
	}

	c.gitilesClient, err = gitiles.NewClient(
		// TODO(olivernewman): Generalize the autogardener to other
		// repositories.
		"turquoise-internal.googlesource.com", "integration", authClient)
	if err != nil {
		return err
	}

	c.bbClient = buildbucketpb.NewBuildsPRPCClient(&prpc.Client{
		C:    authClient,
		Host: "cr-buildbucket.appspot.com",
	})

	c.rdbClient = resultpb.NewResultDBPRPCClient(&prpc.Client{
		C: authClient,
		// TODO(olivernewman): Get the ResultDB host name from the build proto.
		Host: "results.api.cr.dev",
	})

	return nil
}
