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
	"os"
	"strings"

	"github.com/maruel/subcommands"
	"go.chromium.org/luci/auth"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/grpc/prpc"
	"go.chromium.org/luci/luciexe/exe"
	"google.golang.org/genproto/protobuf/field_mask"

	"go.fuchsia.dev/infra/buildbucket"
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
		UsageLine: "ci -gitiles-host <gitiles-host> -gitiles-project <gitiles-project> -base-commit <sha1> -builder <project/bucket/builder> -binary-sizes-json-input <binary-sizes-json-input> -json-output <json-output>",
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
	gitilesHost          string
	gitilesProject       string
	baseCommit           string
	builder              buildbucket.BuilderIDFlag
	binarySizesJSONInput string
	jsonOutput           string
}

func (c *ciRun) Init(defaultAuthOpts auth.Options) {
	c.commonFlags.Init(defaultAuthOpts)
	c.Flags.StringVar(&c.bbHost, "bb-host", "cr-buildbucket.appspot.com", "Buildbucket host to use.")
	c.Flags.StringVar(&c.gitilesHost, "gitiles-host", "", "Gitiles host for base commit.")
	c.Flags.StringVar(&c.gitilesProject, "gitiles-project", "", "Gitiles project for base commit.")
	c.Flags.StringVar(&c.baseCommit, "base-commit", "", "Base commit as sha1.")
	c.Flags.Var(&c.builder, "builder", "Fully-qualified Buildbucket CI builder name to inspect.")
	c.Flags.StringVar(&c.binarySizesJSONInput, "binary-sizes-json-input", "", "Path for input binary sizes object as JSON.")
	c.Flags.StringVar(&c.jsonOutput, "json-output", "-", "Path to output diff to.")
}

func (c *ciRun) Parse() error {
	if err := c.commonFlags.Parse(); err != nil {
		return err
	}
	if c.gitilesHost == "" {
		return errors.New("-gitiles-host is required")
	}
	if strings.HasPrefix(c.gitilesHost, "https://") {
		c.gitilesHost = strings.TrimPrefix(c.gitilesHost, "https://")
	}
	if c.gitilesProject == "" {
		return errors.New("-gitiles-project is required")
	}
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
	// Fetch the CI build with gitiles commit that matches the base commit.
	resp, err := buildsClient.SearchBuilds(ctx, &buildbucketpb.SearchBuildsRequest{
		Predicate: &buildbucketpb.BuildPredicate{
			Builder: builder,
			Tags: []*buildbucketpb.StringPair{
				{
					Key:   "buildset",
					Value: fmt.Sprintf("commit/gitiles/%s/%s/+/%s", c.gitilesHost, c.gitilesProject, c.baseCommit),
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
		return fmt.Errorf("failed to query builds for %s: %w", c.builder.String(), err)
	}
	builds := resp.Builds

	if len(builds) == 0 {
		return fmt.Errorf("no builds found for %s", c.builder.String())
	}
	if len(builds) != 1 {
		return fmt.Errorf("expected exactly one build, got %d", len(builds))
	}
	build := builds[0]
	if build.Status != buildbucketpb.Status_SUCCESS {
		return buildNotSuccessfulError{
			msg:    fmt.Sprintf("a successful build is needed to perform the size diff but got status %s, see https://%s/build/%d", build.Status, c.bbHost, build.Id),
			status: build.Status,
		}
	}

	var rawCIBinarySizes map[string]interface{}
	exe.ParseProperties(build.Output.Properties, map[string]interface{}{
		"binary_sizes": &rawCIBinarySizes,
	})
	if len(rawCIBinarySizes) == 0 {
		return fmt.Errorf("binary_sizes output property is not set, see https://%s/build/%d", c.bbHost, build.Id)
	}
	ciBinarySizes := parseBinarySizes(rawCIBinarySizes)

	// Read binary sizes JSON input.
	jsonInput, err := ioutil.ReadFile(c.binarySizesJSONInput)
	if err != nil {
		return err
	}
	var rawBinarySizes map[string]interface{}
	if err := json.Unmarshal(jsonInput, &rawBinarySizes); err != nil {
		return err
	}
	binarySizes := parseBinarySizes(rawBinarySizes)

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
