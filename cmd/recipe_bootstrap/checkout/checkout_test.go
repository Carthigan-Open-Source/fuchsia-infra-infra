// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"net/url"
	"reflect"
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

func TestSetGitilesCommit(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		input    *buildbucketpb.Build_Input
		remote   string
		ref      string
		expected *buildbucketpb.Build_Input
	}{
		{
			&buildbucketpb.Build_Input{},
			"https://fuchsia.googlesource.com/project",
			"foo",
			&buildbucketpb.Build_Input{
				GitilesCommit: &buildbucketpb.GitilesCommit{
					Host:    "fuchsia.googlesource.com",
					Project: "project",
					Id:      "foo",
				},
			},
		},
	}

	for _, test := range tests {
		SetGitilesCommit(test.input, test.remote, test.ref)
		if !reflect.DeepEqual(test.input, test.expected) {
			t.Fatalf("wanted:\n%v\ngot:\n%v\n", test.input, test.expected)
		}
	}
}

func TestResolveIntegrationURL(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		gerritHost  string
		gitilesHost string
		project     string
		expectedURL string
		expectErr   bool
	}{
		{
			"fuchsia-review.googlesource.com",
			"",
			"integration",
			"https://fuchsia.googlesource.com/integration",
			false,
		},
		{
			"",
			"fuchsia.googlesource.com",
			"integration",
			"https://fuchsia.googlesource.com/integration",
			false,
		},
		{
			"",
			"fuchsia.googlesource.com",
			"fuchsia",
			"https://fuchsia.googlesource.com/integration",
			false,
		},
		{
			"",
			"",
			"",
			"",
			true,
		},
	}

	for _, test := range tests {
		buildInput := buildbucketpb.Build_Input{}
		if test.gerritHost != "" {
			buildInput.GerritChanges = []*buildbucketpb.GerritChange{{Host: test.gerritHost, Project: test.project}}
		} else if test.gitilesHost != "" {
			buildInput.GitilesCommit = &buildbucketpb.GitilesCommit{Host: test.gitilesHost, Project: test.project}
		}
		expectedURL, err := url.Parse(test.expectedURL)
		if err != nil {
			t.Fatalf("invalid test input URL %q", test.expectedURL)
		}
		integrationURL, err := ResolveIntegrationURL(&buildInput)
		if err == nil {
			if test.expectErr {
				t.Fatalf("expected error, got nil")
			}
			if integrationURL.String() != expectedURL.String() {
				t.Fatalf("integration URL %q does not match expected %q", integrationURL, expectedURL)
			}
		} else if !test.expectErr {
			t.Fatalf("got unexpected error %v", err)
		}
	}
}

func TestIsRecipeChange(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		change   *buildbucketpb.GerritChange
		expected bool
	}{
		{
			&buildbucketpb.GerritChange{
				Host:     "fuchsia-review.googlesource.com",
				Project:  "infra/recipes",
				Change:   123456,
				Patchset: 1,
			},
			true,
		},
		{
			&buildbucketpb.GerritChange{
				Host:     "foo-review.googlesource.com",
				Project:  "infra/recipes",
				Change:   123456,
				Patchset: 1,
			},
			false,
		},
		{
			&buildbucketpb.GerritChange{
				Host:     "fuchsia-review.googlesource.com",
				Project:  "fuchsia",
				Change:   123456,
				Patchset: 1,
			},
			false,
		},
	}

	for _, test := range tests {
		ok, err := IsRecipeChange(test.change, "https://fuchsia.googlesource.com/infra/recipes")
		if err != nil {
			t.Fatalf("got unexpected error %v", err)
		}
		if ok != test.expected {
			t.Fatalf("expected %t, got %t", ok, test.expected)
		}
	}
}
