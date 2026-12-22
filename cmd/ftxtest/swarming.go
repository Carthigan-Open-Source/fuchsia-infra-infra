// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.chromium.org/luci/grpc/prpc"
	swarmingv2 "go.chromium.org/luci/swarming/proto/api_v2"
	swarminggrpc "go.chromium.org/luci/swarming/proto/api_v2/grpcpb"
	ftxproto "go.fuchsia.dev/infra/cmd/ftxtest/proto"
)

type Swarming struct {
	instance    string
	tasksClient swarminggrpc.TasksClient
	cas         *CAS
}

const (
	taskPriority         = 200
	taskExpiration       = 5 * time.Hour
	taskExecutionTimeout = 2 * time.Hour
	poolTaskInterval     = 10 * time.Second
	defaultSummaryPath   = "out/summary.json"
)

func NewSwarming(httpClient *http.Client, instance string, cas *CAS) (*Swarming, error) {
	swarming := &Swarming{
		instance: instance,
		cas:      cas,
		tasksClient: swarminggrpc.NewTasksClient(&prpc.Client{
			C:    httpClient,
			Host: fmt.Sprintf("%s.appspot.com", instance),
		}),
	}
	return swarming, nil
}

func (s *Swarming) LaunchTask(ctx context.Context, buildInput *ftxproto.InputProperties, parentTaskId string) (*swarmingv2.TaskRequestMetadataResponse, error) {
	casInput, err := s.casInput(buildInput)
	if err != nil {
		return nil, fmt.Errorf("casInput: %v", err)
	}
	hostTest := buildInput.Test.GetHost()
	properties := &swarmingv2.TaskProperties{
		ExecutionTimeoutSecs: int32(taskExpiration.Seconds()),
		Command:              hostTest.Command,
		CasInputRoot:         casInput,
		Outputs:              []string{"out"},
		Dimensions:           swarmmingStringPair(buildInput.TargetDimensions),
		Env:                  swarmmingStringPair(hostTest.Env),
	}
	slice := &swarmingv2.TaskSlice{
		Properties:     properties,
		ExpirationSecs: int32(taskExpiration.Seconds()),
	}
	if len(buildInput.CipdPackages) > 0 {
		properties.CipdInput = cipdInput(buildInput.CipdPackages)
	}
	return s.tasksClient.NewTask(ctx, &swarmingv2.NewTaskRequest{
		Name:           buildInput.Name,
		ParentTaskId:   parentTaskId,
		ServiceAccount: "internal-artifact-readers@fuchsia-infra.iam.gserviceaccount.com",
		Priority:       taskPriority,
		Realm:          realm(buildInput),
		TaskSlices:     []*swarmingv2.TaskSlice{slice},
	})
}

func (s *Swarming) WaitTask(ctx context.Context, taskId string) error {
	for {
		result, err := s.tasksClient.GetResult(ctx, &swarmingv2.TaskIdWithPerfRequest{
			TaskId:                  taskId,
			IncludePerformanceStats: false,
		})
		if err != nil {
			err = fmt.Errorf("swarming.Task.Result RPC failed: %v", err)
			return err
		}
		if result.State == swarmingv2.TaskState_PENDING || result.State == swarmingv2.TaskState_RUNNING {
			time.Sleep(poolTaskInterval)
			continue
		}
		if result.State != swarmingv2.TaskState_COMPLETED || result.Failure || result.InternalFailure {
			return fmt.Errorf("Task got %s want COMPLETED", result.State)
		}
		return nil
	}
}

func (s *Swarming) casInput(buildInput *ftxproto.InputProperties) (*swarmingv2.CASReference, error) {
	digestSplit := strings.Split(buildInput.InputArtifactsDigest, "/")
	sizeBytes, err := strconv.ParseInt(digestSplit[1], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("sizeBytes: %v", err)
	}
	return &swarmingv2.CASReference{
		CasInstance: fmt.Sprintf("projects/%s/instances/default_instance", s.instance),
		Digest: &swarmingv2.Digest{
			Hash:      digestSplit[0],
			SizeBytes: sizeBytes,
		},
	}, nil
}

func cipdInput(cipdPackages []*ftxproto.CipdPackage) *swarmingv2.CipdInput {
	packages := []*swarmingv2.CipdPackage{}
	for _, inputPkg := range cipdPackages {
		packages = append(packages, &swarmingv2.CipdPackage{
			Path:        inputPkg.Path,
			Version:     inputPkg.Version,
			PackageName: inputPkg.Name,
		})
	}
	return &swarmingv2.CipdInput{
		Packages: packages,
	}
}

func swarmmingStringPair(m map[string]string) []*swarmingv2.StringPair {
	result := []*swarmingv2.StringPair{}
	for key, value := range m {
		result = append(result, &swarmingv2.StringPair{
			Key:   key,
			Value: value,
		})
	}
	return result
}

func realm(buildInput *ftxproto.InputProperties) string {
	if buildInput.External {
		return "fuchsia:try"
	} else {
		return "turquoise:global.try"
	}
}

// testSummary determines the data for out/summary.json
type testSummary struct {
	Success bool `json:"success"`
}

func (s *Swarming) CheckTestFailure(ctx context.Context, taskId string, buildInput *ftxproto.InputProperties, buildOutput *ftxproto.OutputProperties) error {
	task, err := s.tasksClient.GetResult(ctx, &swarmingv2.TaskIdWithPerfRequest{
		TaskId:                  taskId,
		IncludePerformanceStats: false,
	})
	if err != nil {
		return fmt.Errorf("task.request: %v", err)
	}
	if task.CasOutputRoot == nil || task.CasOutputRoot.Digest == nil {
		return errors.New("Swarming task did not produce CAS output")
	}
	d := task.CasOutputRoot.Digest
	buildOutput.OutputArtifactsDigest = fmt.Sprintf("%s/%d", d.Hash, d.SizeBytes)
	dir, err := s.cas.Download(ctx, d.Hash, d.SizeBytes)
	if err != nil {
		return fmt.Errorf("cas.Download: %v", err)
	}
	summaryPath := defaultSummaryPath
	if buildInput.SummaryPath != "" {
		summaryPath = buildInput.SummaryPath
	}
	summary := testSummary{}
	err = readJSON(filepath.Join(dir, summaryPath), &summary)
	if err != nil {

		return fmt.Errorf("readJSON: %v", err)
	}
	if !summary.Success {
		return errors.New("Test failure")
	}
	return nil
}

func readJSON(filename string, out any) error {
	rawData, err := os.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("os.ReadFile: %v", err)
	}
	err = json.Unmarshal(rawData, out)
	if err != nil {
		return fmt.Errorf("json.Unmarshal: %v", err)
	}
	return nil
}
