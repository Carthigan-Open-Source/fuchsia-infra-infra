// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"time"

	"github.com/golang/protobuf/ptypes/timestamp"
	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
	"go.chromium.org/luci/logdog/client/butlerlib/bootstrap"
	"go.chromium.org/luci/logdog/common/types"
	"go.chromium.org/luci/luciexe/exe"
)

// A function which consumes a Build.proto, to be called within runStep.
type stepFunc func(context.Context, *buildbucketpb.Build) error

type stepRunner struct {
	build     *buildbucketpb.Build
	send      exe.BuildSender
	bootstrap *bootstrap.Bootstrap
}

// Calls a stepFunc and adds a Step into build.Steps.
// Write non-nil error to a LogDog stream.
func (sr *stepRunner) runStep(ctx context.Context, name string, f stepFunc) error {
	// Run the step.
	start := time.Now().Unix()
	err := f(ctx, sr.build)
	end := time.Now().Unix()

	// If there is an error, mark the step purple and attach a stderr log.
	var status buildbucketpb.Status
	logs := []*buildbucketpb.Log{}
	if err != nil {
		status = buildbucketpb.Status_INFRA_FAILURE
		log, logErr := sr.getStderrLog(ctx, name, err)
		if logErr != nil {
			return logErr
		}
		logs = append(logs, log)
	} else {
		status = buildbucketpb.Status_SUCCESS
	}

	step := buildbucketpb.Step{
		Name:      name,
		StartTime: &timestamp.Timestamp{Seconds: start},
		EndTime:   &timestamp.Timestamp{Seconds: end},
		Status:    status,
		Logs:      logs,
	}
	sr.build.Steps = append(sr.build.Steps, &step)
	sr.send()
	return err
}

// Writes a step error to a LogDog stream and returns a Log.
func (sr *stepRunner) getStderrLog(ctx context.Context, name string, stepErr error) (*buildbucketpb.Log, error) {
	streamName, err := types.MakeStreamName("", name, "stderr")
	if err != nil {
		return nil, err
	}
	wc, err := sr.bootstrap.Client.NewTextStream(ctx, streamName)
	defer wc.Close()
	if err != nil {
		return nil, err
	}
	if _, err := wc.Write([]byte(stepErr.Error())); err != nil {
		return nil, err
	}
	streamAddr := types.StreamAddr{
		Host:    sr.bootstrap.CoordinatorHost,
		Project: sr.bootstrap.Project,
		Path:    sr.bootstrap.Prefix.AsPathPrefix(streamName),
	}
	log := buildbucketpb.Log{
		Name: "stderr",
		Url:  streamAddr.String(),
	}
	return &log, nil
}
