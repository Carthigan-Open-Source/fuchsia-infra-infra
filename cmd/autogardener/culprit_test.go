// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"math/rand"
	"testing"

	"github.com/google/go-cmp/cmp"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	resultpb "go.chromium.org/luci/resultdb/proto/v1"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestClusterFailureModes(t *testing.T) {
	buildResults := []buildResult{
		{
			Build: failedBuild(),
			FailedTests: []*resultpb.TestResult{
				failedTest("foo", "foo failed"),
			},
		},
		{
			Build: failedBuild(),
			FailedTests: []*resultpb.TestResult{
				failedTest("foo", "foo failed"),
			},
		},
		{
			Build: failedBuild(),
			FailedTests: []*resultpb.TestResult{
				failedTest("bar", "bar failed"),
			},
		},
		{
			Build: failedBuild(),
			FailedTests: []*resultpb.TestResult{
				failedTest("quux", "quux failed"),
			},
		},
	}

	clusters := clusterFailureModes(buildResults)
	want := map[failureSignature][]buildResult{
		{
			FailedTest:    "foo",
			FailureReason: "foo failed",
		}: buildResults[:2],
	}
	if diff := cmp.Diff(want, clusters, protocmp.Transform()); diff != "" {
		t.Errorf("Got wrong clusters (-want +got):\n%s", diff)
	}
}

func failedBuild() *buildbucketpb.Build {
	return &buildbucketpb.Build{
		Id:     rand.Int63(),
		Status: buildbucketpb.Status_FAILURE,
	}
}

func failedTest(testID, failureReason string) *resultpb.TestResult {
	return &resultpb.TestResult{
		TestId: testID,
		FailureReason: &resultpb.FailureReason{
			PrimaryErrorMessage: failureReason,
		},
	}
}

func TestIntegrationProjectName(t *testing.T) {
	props, err := structpb.NewStruct(map[string]any{
		"checkout_info": map[string]any{
			"manifest_project": "foo",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := &buildbucketpb.Build{
		Output: &buildbucketpb.Build_Output{Properties: props},
	}
	want := "foo"
	got, err := integrationProjectName(b)
	if err != nil {
		t.Fatal(err)
	}
	if want != got {
		t.Errorf("Wanted integration project name %q, got %q", want, got)
	}
}

func TestIntegrationProjectName_Error(t *testing.T) {
	props, err := structpb.NewStruct(map[string]any{
		"checkout_info": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := &buildbucketpb.Build{
		Output: &buildbucketpb.Build_Output{Properties: props},
	}
	got, err := integrationProjectName(b)
	if err == nil {
		t.Fatalf("Expected an error, got %q", got)
	}
	want := "build 0 has no `checkout_info.manifest_project` property"
	if err.Error() != want {
		t.Errorf("Wanted error %q, got %q", want, err.Error())
	}
}
