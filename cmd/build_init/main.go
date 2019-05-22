// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package main initializes a Fuchsia Buildbucket build by creating a checkout of the
// specified integration repository according to the current build input. Clients should
// run this in the directory where they want the repository to be checked out.
//
// Fuchsia build specs are stored in the integration repository. When //integration is
// modified, the build should use the patched //integration instead of HEAD, so this tool
// should be run as one of the first recipe steps.
//
// Eventually, it will be run as the first subcommand under kitchen, and execute recipes
// itself. For now, it prints the appropriate spec to stdout. This MUST be called after
// the input Buildbucket build has been resolved to contain a Gitiles commit. The
// build.proto object written to stdin must be base64 encoded to avoid logging invalid
// UTF-8 characters which breaks logdog.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"net/url"
	"os"

	"github.com/golang/protobuf/proto"

	"fuchsia.googlesource.com/infra/infra/cmd/build_init/checkout"
	"fuchsia.googlesource.com/infra/infra/cmd/build_init/executable"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

const (
	// The directory containing specs in the integration repository.
	defaultSpecDir = "infra/config/generated"
	defaultGitPath = "/usr/bin/git"
)

// Command line flags.
var (
	// The host where the integration repository lives.
	integrationHost string

	// The name of the integration repository.
	integrationProject string

	// The path to the git executable.
	gitPath string

	// The directory containing specs in the integration repository.
	specDir string
)

// Variables derived from user input.
var (
	// The URL to the integration repository.
	integrationURL url.URL

	// The build.proto object read from stdin.
	build buildbucketpb.Build
)

func init() {
	// Required
	flag.StringVar(&integrationHost, "integration_host", "", "The URL of the integration repository")
	flag.StringVar(&integrationProject, "integration_project", "", "The name of the integration repository")

	// Optional
	flag.StringVar(&gitPath, "git", defaultGitPath, "The path to git")
	flag.StringVar(&specDir, "spec_dir", defaultSpecDir, "The directory containing specs in the integration repository")
}

func main() {
	flag.Parse()
	if err := validateInputs(); err != nil {
		log.Fatal(err)
	}
	if err := execute(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func validateInputs() error {
	if gitPath == "" {
		return errors.New("missing -git")
	}
	if integrationHost == "" {
		return errors.New("missing -integration_host")
	}
	if integrationProject == "" {
		return errors.New("missing -integration_project")
	}
	integrationURL = url.URL{
		Scheme: "https",
		Host:   integrationHost,
		Path:   "/" + integrationProject,
	}

	buildProto, err := loadBuildProto(os.Stdin)
	if err != nil {
		return fmt.Errorf("failed to read build.proto: %v", err)
	}
	build = *buildProto

	return nil
}

func execute(ctx context.Context) error {
	checkoutStrategy, err := checkout.NewStrategy(*build.Input, integrationURL)
	if err != nil {
		return err
	}
	git := executable.Executable(gitPath)
	if err := checkoutStrategy.Checkout(git); err != nil {
		return err
	}

	specPath := fmt.Sprintf("%s/%s/%s", specDir, build.Builder.Bucket, build.Builder.Builder)
	fd, err := os.Open(specPath)
	if err != nil {
		return err
	}
	defer fd.Close()
	if _, err := io.Copy(os.Stdout, fd); err != nil {
		return err
	}
	return nil
}

// Loads a buildbucketpb.Build message from the given reader. The input must be base64.
func loadBuildProto(r io.Reader) (*buildbucketpb.Build, error) {
	build := new(buildbucketpb.Build)
	decoder := base64.NewDecoder(base64.StdEncoding, r)
	bytes, err := ioutil.ReadAll(decoder)
	if err != nil {
		return nil, fmt.Errorf("failed to read build.proto: %v", err)
	}
	if err := proto.Unmarshal(bytes, build); err != nil {
		return nil, fmt.Errorf("failed to unmarshal build.proto: %v", err)
	}
	return build, nil
}
