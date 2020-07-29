// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"fmt"
	"net/url"
	"strings"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

// Resolve a build input's integration URL.
func resolveIntegrationURL(buildInput *buildbucketpb.Build_Input) (*url.URL, error) {
	var host string
	if changes := buildInput.GetGerritChanges(); changes != nil {
		host = strings.ReplaceAll(changes[0].GetHost(), "-review.googlesource.com", ".googlesource.com")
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
