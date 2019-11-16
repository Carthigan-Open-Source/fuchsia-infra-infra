// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/logdog/client/butlerlib/bootstrap"
	"go.chromium.org/luci/logdog/client/butlerlib/streamclient"
)

func successfulStep(ctx context.Context, build *buildbucketpb.Build) error {
	return nil
}

func failingStep(ctx context.Context, build *buildbucketpb.Build) error {
	return errors.New("step failed")
}

func mockBuildSender() {}

func TestRunStep(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		stepName        string
		stepFunc        stepFunc
		bootstrap       *bootstrap.Bootstrap
		expectedStatus  buildbucketpb.Status
		expectedLogName string
		expectedLogUrl  string
		expectedErr     bool
	}{
		{
			"successful step",
			successfulStep,
			&bootstrap.Bootstrap{
				CoordinatorHost: "foohost",
				Project:         "fooproject",
				Prefix:          "fooprefix",
				Client:          streamclient.NewFake("stderr").Client,
			},
			buildbucketpb.Status_SUCCESS,
			"",
			"",
			false,
		},
		{
			"failing step",
			failingStep,
			&bootstrap.Bootstrap{
				CoordinatorHost: "foohost",
				Project:         "fooproject",
				Prefix:          "fooprefix",
				Client:          streamclient.NewFake("stderr").Client,
			},
			buildbucketpb.Status_INFRA_FAILURE,
			"stderr",
			"logdog://foohost/fooproject/fooprefix/+/failing_step/stderr",
			true,
		},
	}

	for _, test := range tests {
		ctx := context.Background()
		build := buildbucketpb.Build{Steps: []*buildbucketpb.Step{}}
		sr := stepRunner{
			build:     &build,
			send:      mockBuildSender,
			bootstrap: test.bootstrap,
		}
		err := sr.runStep(ctx, test.stepName, test.stepFunc)
		step := build.Steps[0]
		if step.Name != test.stepName {
			t.Fatalf("expected step name %s, got %s", test.stepName, step.Name)
		}
		if step.Status != test.expectedStatus {
			t.Fatalf("expected status %s, got %s", test.expectedStatus, step.Status)
		}
		if test.expectedLogName != "" {
			log := step.Logs[0]
			if log.Name != test.expectedLogName {
				t.Fatalf("expected log name %s, got %s", test.expectedLogName, log.Name)
			}
			if log.Url != test.expectedLogUrl {
				t.Fatalf("expected log url %s, got %s", test.expectedLogUrl, log.Url)
			}
		}
		if err == nil {
			if test.expectedErr {
				t.Fatalf("expected error, got nil")
			}
		} else if !test.expectedErr {
			t.Fatalf("got unexpected error %v", err)
		}
	}
}
