// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/ioutil"
	"log"
	"os"
	"strings"
	"time"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/common/retry"
	"go.chromium.org/luci/common/retry/transient"
	"go.chromium.org/luci/grpc/prpc"
	"go.chromium.org/luci/luciexe/exe"
	"google.golang.org/genproto/protobuf/field_mask"

	"go.fuchsia.dev/infra/buildbucket"
	"go.fuchsia.dev/infra/cmd/size_check/sizes"
	"go.fuchsia.dev/infra/cmd/size_diff/diff"
)

// The exit code to emit when the CI build does not have Buildbucket status
// SUCCESS.
const buildNotSuccessfulExitCode = 2

type buildNotSuccessfulError struct {
	msg    string
	status buildbucketpb.Status
}

func (e buildNotSuccessfulError) Error() string { return e.msg }

func cmdCI(authOpts auth.Options) *subcommands.Command {
	return &subcommands.Command{
		UsageLine: "ci -gitiles-remote <gitiles-remote> -base-commit <sha1> -builder <project/bucket/builder> -binary-sizes-json-input <binary-sizes-json-input> -json-output <json-output>",
		ShortDesc: "Compute diff of the input binary sizes object against a binary sizes object from CI.",
		LongDesc:  "Compute diff of the input binary sizes object against a binary sizes object from CI.",
		CommandRun: func() subcommands.CommandRun {
			c := &ciRun{}
			c.Init(authOpts)
			return c
		},
	}
}

type ciRun struct {
	commonFlags
	bbHost               string
	gitilesRemote        string
	baseCommit           string
	builder              buildbucket.BuilderIDFlag
	binarySizesJSONInput string
	jsonOutput           string
}

func (c *ciRun) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.StringVar(&c.bbHost, "bb-host", "cr-buildbucket.appspot.com", "Buildbucket host to use.")
	c.Flags.StringVar(&c.gitilesRemote, "gitiles-remote", "", "Gitiles remote for base commit.")
	c.Flags.StringVar(&c.baseCommit, "base-commit", "", "Base commit as sha1.")
	c.Flags.Var(&c.builder, "builder", "Fully-qualified Buildbucket CI builder name to inspect.")
	c.Flags.StringVar(&c.binarySizesJSONInput, "binary-sizes-json-input", "", "Path for input binary sizes object as JSON.")
	c.Flags.StringVar(&c.jsonOutput, "json-output", "-", "Path to output diff to.")
}

func (c *ciRun) Parse() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	if c.gitilesRemote == "" {
		return errors.New("-gitiles-remote is required")
	}
	c.gitilesRemote = strings.TrimPrefix(c.gitilesRemote, "https://")
	if c.baseCommit == "" {
		return errors.New("-base-commit is required")
	}
	if &c.builder == nil {
		return errors.New("-builder is required")
	}
	if c.binarySizesJSONInput == "" {
		return errors.New("-binary-sizes-json-input is required")
	}
	if c.jsonOutput == "" {
		return errors.New("-json-output is required")
	}
	return nil
}

// searchForBuild gets the CI build with gitiles commit matching the base
// commit.
func searchForBuild(ctx context.Context, buildsClient buildbucketpb.BuildsClient, builder *buildbucketpb.BuilderID, gitilesRemote, baseCommit string) (*buildbucketpb.Build, error) {
	resp, err := buildsClient.SearchBuilds(ctx, &buildbucketpb.SearchBuildsRequest{
		Predicate: &buildbucketpb.BuildPredicate{
			Builder: builder,
			Tags: []*buildbucketpb.StringPair{
				{
					Key:   "buildset",
					Value: fmt.Sprintf("commit/gitiles/%s/+/%s", gitilesRemote, baseCommit),
				},
			},
		},
		Fields: &field_mask.FieldMask{Paths: []string{
			"builds.*.id",
			"builds.*.status",
			"builds.*.output.properties.fields.binary_sizes",
		}},
		PageSize: int32(1),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query builds for %s: %w", builder.String(), err)
	}
	builds := resp.Builds
	if len(builds) == 0 {
		return nil, fmt.Errorf("no builds found for %s", builder.String())
	}
	if len(builds) != 1 {
		return nil, fmt.Errorf("expected exactly one build, got %d", len(builds))
	}
	return builds[0], nil
}

// waitForBuildCompletion waits up to 5 minutes for the given build to complete,
// as CI could be on the cusp of completion.
func waitForBuildCompletion(ctx context.Context, buildsClient buildbucketpb.BuildsClient, buildId int64, buildLink string) (*buildbucketpb.Build, error) {
	retryPolicy := transient.Only(func() retry.Iterator {
		return &retry.ExponentialBackoff{
			Limited: retry.Limited{
				Delay:   time.Minute,
				Retries: 5,
			},
			Multiplier: 1,
		}
	})
	var build *buildbucketpb.Build
	if err := retry.Retry(ctx, retryPolicy, func() error {
		var err error
		build, err = buildsClient.GetBuild(ctx, &buildbucketpb.GetBuildRequest{
			Id: buildId,
			Fields: &field_mask.FieldMask{Paths: []string{
				"id",
				"status",
				"output.properties.fields.binary_sizes",
			}},
		})
		if err != nil {
			return fmt.Errorf("failed to get build %d: %w", buildId, err)
		}
		if build.Status == buildbucketpb.Status_STARTED {
			err := buildNotSuccessfulError{
				msg:    fmt.Sprintf("a finished build is needed to attempt the size diff but got status %s, see %s", build.Status, buildLink),
				status: build.Status,
			}
			log.Printf("%s is still status %s", buildLink, build.Status)
			return transient.Tag.Apply(err)
		}
		return nil
	}, nil); err != nil {
		return nil, err
	}
	return build, nil
}

func (c *ciRun) main() error {
	ctx := context.Background()
	authClient, err := auth.NewAuthenticator(ctx, auth.OptionalLogin, c.parsedAuthOpts).Client()
	if err != nil {
		return fmt.Errorf("failed to initialize auth client: %w", err)
	}

	buildsClient := buildbucketpb.NewBuildsPRPCClient(&prpc.Client{
		C:    authClient,
		Host: c.bbHost,
	})
	builder, ok := c.builder.Get().(*buildbucketpb.BuilderID)
	if !ok {
		return errors.New("builder input is not of the form project/bucket/builder")
	}

	build, err := searchForBuild(ctx, buildsClient, builder, c.gitilesRemote, c.baseCommit)
	if err != nil {
		return err
	}

	buildLink := fmt.Sprintf("https://%s/build/%d", c.bbHost, build.Id)
	if build.Status == buildbucketpb.Status_STARTED {
		build, err = waitForBuildCompletion(ctx, buildsClient, build.Id, buildLink)
		if err != nil {
			return err
		}
	}

	if build.Status != buildbucketpb.Status_SUCCESS {
		return buildNotSuccessfulError{
			msg:    fmt.Sprintf("a successful build is needed to perform the size diff but got status %s, see %s", build.Status, buildLink),
			status: build.Status,
		}
	}

	var rawCIBinarySizes map[string]interface{}
	exe.ParseProperties(build.Output.Properties, map[string]interface{}{
		"binary_sizes": &rawCIBinarySizes,
	})
	if len(rawCIBinarySizes) == 0 {
		return fmt.Errorf("binary_sizes output property is not set, see %s", buildLink)
	}
	ciBinarySizes := sizes.Parse(rawCIBinarySizes)

	// Read binary sizes JSON input.
	jsonInput, err := ioutil.ReadFile(c.binarySizesJSONInput)
	if err != nil {
		return err
	}
	var rawBinarySizes map[string]interface{}
	if err := json.Unmarshal(jsonInput, &rawBinarySizes); err != nil {
		return err
	}
	binarySizes := sizes.Parse(rawBinarySizes)

	diff, err := diff.DiffBinarySizes(binarySizes, ciBinarySizes)
	if err != nil {
		return fmt.Errorf("failed to compute diff: %w", err)
	}
	diff.BaselineBuildID = build.Id

	// Emit diff to -json-output.
	out := os.Stdout
	if c.jsonOutput != "-" {
		out, err = os.Create(c.jsonOutput)
		if err != nil {
			return err
		}
		defer out.Close()
	}
	data, err := json.MarshalIndent(diff, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	_, err = out.Write(data)
	return err
}

func (c *ciRun) Run(a subcommands.Application, args []string, env subcommands.Env) int {
	if err := c.Parse(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		return 1
	}

	if err := c.main(); err != nil {
		fmt.Fprintf(a.GetErr(), "%s: %s\n", a.GetName(), err)
		var maybeBuildNotSuccessfulError buildNotSuccessfulError
		if errors.As(err, &maybeBuildNotSuccessfulError) {
			return buildNotSuccessfulExitCode
		}
		return 1
	}
	return 0
}
