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
	"go.fuchsia.dev/infra/functools"
	"go.fuchsia.dev/infra/gitiles"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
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

	buildResults, err := c.fetchBuildResults(ctx)
	if err != nil {
		return err
	}

	clusters := clusterFailureModes(buildResults)

	noun := "cluster"
	if len(clusters) != 1 {
		noun += "s"
	}
	fmt.Printf("Found %d %s\n", len(clusters), noun)

	return nil
}

// fetchBuildResults downloads the build proto and failed test names for each
// build.
func (c *culpritCmd) fetchBuildResults(ctx context.Context) ([]buildResult, error) {
	var res []buildResult
	for _, buildID := range c.buildIDs {
		build, err := c.bbClient.GetBuild(ctx, &buildbucketpb.GetBuildRequest{
			Id: buildID,
			Mask: &buildbucketpb.BuildMask{
				Fields: &fieldmaskpb.FieldMask{
					Paths: []string{
						"id",
						"builder",
						"status",
						"start_time",
						"summary_markdown",
						"input",
						"output.properties",
						"infra.resultdb",
					},
				},
			},
		})
		if err != nil {
			return nil, err
		}

		resp, err := c.rdbClient.QueryTestResults(ctx, &resultpb.QueryTestResultsRequest{
			Invocations: []string{build.Infra.Resultdb.Invocation},
			Predicate: &resultpb.TestResultPredicate{
				// Only include non-exonerated failed tests.
				Expectancy: resultpb.TestResultPredicate_VARIANTS_WITH_UNEXPECTED_RESULTS,
			},
			ReadMask: &fieldmaskpb.FieldMask{
				Paths: []string{"test_id", "status", "tags", "failure_reason"},
			},
		})
		if err != nil {
			return nil, err
		}

		failedTests := functools.Filter(resp.TestResults, func(t *resultpb.TestResult) bool {
			for _, tag := range t.Tags {
				// Only consider top-level test suites. Test cases don't yet
				// have all the metadata we care about.
				if tag.Key == "test_case_count" {
					return true
				}
			}
			return false
		})

		res = append(res, buildResult{
			Build:       build,
			FailedTests: failedTests,
		})
	}
	return res, nil
}

// clusterFailureModes takes a set of failed builds and attempts to cluster them
// into groups by common failure reason. A single build might be included in
// multiple clusters if it had multiple failure reasons.
//
// If *any* cluster has more than one build, then we'll only return clusters
// that appear with more than one build. Any failure mode that appears only once
// is much less likely to be significant than a failure mode that appears
// multiple times.
func clusterFailureModes(buildResults []buildResult) map[failureSignature][]buildResult {
	clusters := make(map[failureSignature][]buildResult)
	for _, br := range buildResults {
		if len(br.FailedTests) == 0 {
			continue
		}

		for _, test := range br.FailedTests {
			sig := failureSignature{
				FailedTest: test.TestId,
			}
			if test.FailureReason != nil {
				sig.FailureReason = test.FailureReason.PrimaryErrorMessage
			}
			clusters[sig] = append(clusters[sig], br)
		}
	}

	minRequiredSize := 1
	for _, cluster := range clusters {
		if len(cluster) > 1 {
			minRequiredSize = 2
			break
		}
	}

	for sig, buildResults := range clusters {
		if len(buildResults) < minRequiredSize {
			delete(clusters, sig)
		}
	}

	return clusters
}
