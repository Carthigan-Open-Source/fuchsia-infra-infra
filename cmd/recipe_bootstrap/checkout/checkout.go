// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"fmt"
	"net/url"
	"strings"

	"go.fuchsia.dev/infra/cmd/build_init/checkout"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

// Set a build input's GitilesCommit corresponding to a remote and ref.
func SetGitilesCommit(buildInput *buildbucketpb.Build_Input, remote string, ref string) error {
	remoteURL, err := url.Parse(remote)
	if err != nil {
		return fmt.Errorf("could not parse URL %s", remote)
	}
	buildInput.GitilesCommit = &buildbucketpb.GitilesCommit{
		Host:    remoteURL.Host,
		Project: strings.TrimLeft(remoteURL.Path, "/"),
		Id:      ref,
	}
	return nil
}

// Resolve a build input's integration URL.
func ResolveIntegrationURL(buildInput *buildbucketpb.Build_Input) (*url.URL, error) {
	var host string
	if changes := buildInput.GetGerritChanges(); changes != nil {
		host = checkout.RemoveCodeReviewSuffix(changes[0].GetHost())
	} else if gitilesCommit := buildInput.GetGitilesCommit(); gitilesCommit != nil {
		host = gitilesCommit.GetHost()
	} else {
		return nil, fmt.Errorf("could not resolve host")
	}
	return &url.URL{
		Scheme: "https",
		Host:   host,
		Path:   "integration",
	}, nil
}

// Check whether a change is a recipe change.
func IsRecipeChange(change *buildbucketpb.GerritChange, remote string) (bool, error) {
	remoteURL, err := url.Parse(remote)
	if err != nil {
		return false, fmt.Errorf("could not parse URL %s", remote)
	}
	if change.Project == strings.TrimLeft(remoteURL.Path, "/") && checkout.RemoveCodeReviewSuffix(change.GetHost()) == remoteURL.Host {
		return true, nil
	}
	return false, nil
}
