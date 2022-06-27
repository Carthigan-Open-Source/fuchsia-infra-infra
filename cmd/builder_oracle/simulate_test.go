// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.fuchsia.dev/infra/cmd/builder_oracle/types"
)

func TestSimulate(t *testing.T) {
	// default test vars
	startTime := time.Now()
	endTime := startTime.Add(30 * time.Minute)
	idleBots := map[string]int{
		"internal_a": 3,
		"internal_b": 1,
		"external_a": 3,
		"external_b": 1,
	}
	commitQueueAttempts := []types.CommitQueueAttempt{
		{
			StartTime:   time.Now().Add(30 * time.Second),
			ConfigGroup: "fuchsia-fuchsia",
		},
	}
	builderProfiles := map[string]types.BuilderProfile{
		"builder_a": {
			Builder:              "builder_a",
			FlakeRate:            0.02,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "a",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
					Expiration:          300 * time.Minute,
				},
			},
		},
		"builder_b": {
			Builder:              "builder_b",
			FlakeRate:            0.00,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "b",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
					Expiration:          300 * time.Minute,
				},
			},
		},
	}

	testCases := []struct {
		name     string
		cmd      *simulateCmd
		taskRuns []types.TestingTask
		expected map[string]DeviceStatistics
	}{
		{
			name:     "Handles input of length 0 for taskRuns",
			cmd:      &simulateCmd{},
			taskRuns: []types.TestingTask{},
			expected: map[string]DeviceStatistics{},
		},
		{
			name: "Returns nonzero waitingTimes with limited worker bandwidth",
			cmd:  &simulateCmd{},
			taskRuns: []types.TestingTask{
				// releases the bot at 90s
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Second,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
				// releases the bot at 170s
				{
					Builder:         "builder_b",
					CreateTime:      startTime.Add(75 * time.Second),
					Duration:        10 * time.Second,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
			},
			expected: map[string]DeviceStatistics{
				"internal_b": {
					PendingMean:              7500 * time.Millisecond,
					PendingP75:               15 * time.Second,
					PendingP99:               15 * time.Second,
					AvailableCapacityPercent: 90.27777777777777,
					Builders: map[string]time.Duration{
						"builder_b": 20 * time.Second,
					},
				},
			},
		},
		{
			name: "Can remove runs using cqRemove",
			cmd: &simulateCmd{
				cqRemove: []CQRemoveBuilder{
					{
						Builder: "builder_b",
					},
				},
			},
			taskRuns: []types.TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					DeviceType:      "internal_b",
					Duration:        10 * time.Minute,
					Expiration:      300 * time.Minute,
					IsTry:           false,
					PendingDuration: 0,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
					PendingDuration: 0,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
			},
			expected: map[string]DeviceStatistics{
				"internal_b": {
					PendingMean:              0 * time.Second,
					PendingP75:               0 * time.Second,
					PendingP99:               0 * time.Second,
					AvailableCapacityPercent: 62.22222222222222,
					Builders: map[string]time.Duration{
						"builder_b": 10 * time.Minute,
					},
				},
			},
		},
		{
			name: "Can remove runs using ciRemove",
			cmd: &simulateCmd{
				ciRemove: []CIRemoveBuilder{
					{
						Builder: "builder_b",
					},
				}},
			taskRuns: []types.TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           false,
					Expiration:      300 * time.Minute,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           false,
					Expiration:      300 * time.Minute,
				},
			},
			expected: map[string]DeviceStatistics{
				"internal_b": {
					PendingMean:              0 * time.Second,
					PendingP75:               0 * time.Second,
					PendingP99:               0 * time.Second,
					AvailableCapacityPercent: 62.22222222222222,
					Builders: map[string]time.Duration{
						"builder_b": 10 * time.Minute,
					},
				},
			},
		},
		{
			name: "Can add runs using ciAdd",
			cmd: &simulateCmd{
				ciAdd: []CIAddBuilder{
					{
						Builder: "builder_b",
					},
				},
			},
			taskRuns: []types.TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        1 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "internal_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
			},
			expected: map[string]DeviceStatistics{
				"internal_b": {
					PendingMean:              20 * time.Second,
					PendingP75:               0 * time.Second,
					PendingP99:               140 * time.Second,
					AvailableCapacityPercent: 47.22222222222222,
					Builders: map[string]time.Duration{
						"builder_b": 7 * time.Minute,
					},
				},
			},
		},
		{
			name: "Can add runs using cqAdd",
			cmd: &simulateCmd{
				cqAdd: []CQAddBuilder{
					{
						Builder:     "builder_b",
						ConfigGroup: "fuchsia-fuchsia",
					},
				},
			},
			taskRuns: []types.TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        1 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "external_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
			},
			expected: map[string]DeviceStatistics{
				"external_b": {
					PendingMean:              55 * time.Second,
					PendingP75:               110 * time.Second,
					PendingP99:               110 * time.Second,
					AvailableCapacityPercent: 87.5,
					Builders: map[string]time.Duration{
						"builder_b": 2 * time.Minute,
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			sim := Simulator{
				baseline:           false,
				startTime:          startTime,
				endTime:            endTime,
				originalIdleBots:   idleBots,
				originalTaskRuns:   tc.taskRuns,
				originalCqAttempts: commitQueueAttempts,
				builderProfiles:    builderProfiles,
				cqRemove:           tc.cmd.cqRemove,
				ciRemove:           tc.cmd.ciRemove,
				cqAdd:              tc.cmd.cqAdd,
				ciAdd:              tc.cmd.ciAdd,
			}
			res := sim.simulate()
			if diff := cmp.Diff(res.BotStats, tc.expected); diff != "" {
				t.Fatalf("unexpected output: (-got +want):\n%s", diff)
			}
		})
	}
}

func TestProcessCiTriggers(t *testing.T) {
	// default test vars
	currTime := time.Now()
	timestepIncrement := 5 * time.Second
	builderProfiles := map[string]types.BuilderProfile{
		"builder_a": {
			Builder:              "builder_a",
			FlakeRate:            0.02,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "a",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
					Expiration:          300 * time.Minute,
				},
			},
		},
		"builder_b": {
			Builder:              "builder_b",
			FlakeRate:            0.00,
			NumBuilds:            100,
			AverageBuildDuration: 4 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "b",
					AverageTasks:        1,
					AverageTaskDuration: 30 * time.Second,
					Expiration:          300 * time.Minute,
				},
			},
		},
	}

	testCases := []struct {
		name                 string
		ciTriggers           map[string]time.Time
		expectedWaitingTasks []types.TestingTask
		expectedCiTriggers   map[string]time.Time
	}{
		{
			name: "Enqueues no subtasks if no triggers are ready",
			ciTriggers: map[string]time.Time{
				"builder_a": currTime.Add(20 * time.Second),
				"builder_b": currTime.Add(15 * time.Second),
				"builder_c": currTime.Add(10 * time.Second),
			},
			expectedWaitingTasks: []types.TestingTask{},
			expectedCiTriggers: map[string]time.Time{
				"builder_a": currTime.Add(20 * time.Second),
				"builder_b": currTime.Add(15 * time.Second),
				"builder_c": currTime.Add(10 * time.Second),
			},
		},
		{
			name: "Enqueues to waitingBuilders if there is a trigger ready",
			ciTriggers: map[string]time.Time{
				"builder_a": currTime.Add(-1 * time.Second),
				"builder_b": currTime.Add(15 * time.Second),
				"builder_c": currTime.Add(10 * time.Second),
			},
			expectedWaitingTasks: []types.TestingTask{
				{
					Builder:         "builder_a",
					CreateTime:      currTime,
					DeviceType:      "internal_a",
					Duration:        1 * time.Minute,
					Expiration:      300 * time.Minute,
					IsTry:           false,
					PendingDuration: 0,
				},
			},
			expectedCiTriggers: map[string]time.Time{
				"builder_a": currTime.Add(5 * time.Minute),
				"builder_b": currTime.Add(15 * time.Second),
				"builder_c": currTime.Add(10 * time.Second),
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctcopy := map[string]time.Time{}
			waitingTasks := []types.TestingTask{}
			idleBots := map[string]int{
				"internal_a": 1,
				"internal_b": 0,
				"external_a": 1,
				"external_b": 0,
			}

			for k, v := range tc.ciTriggers {
				ctcopy[k] = v
			}
			sim := Simulator{
				baseline:          false,
				builderProfiles:   builderProfiles,
				currTime:          currTime,
				ciTriggers:        ctcopy,
				idleBots:          idleBots,
				timestepIncrement: timestepIncrement,
				waitingTasks:      waitingTasks,
			}
			sim.processCITriggers()
			if diff := cmp.Diff(sim.waitingTasks, tc.expectedWaitingTasks); diff != "" {
				t.Fatalf("unexpected output: (-got +want):\n%s", diff)
			}
			if diff := cmp.Diff(sim.ciTriggers, tc.expectedCiTriggers); diff != "" {
				t.Fatalf("unexpected output: (-got +want):\n%s", diff)
			}
		})
	}
}

func TestProcessCqAttempts(t *testing.T) {
	// default test vars
	currTime := time.Now()
	builderProfiles := map[string]types.BuilderProfile{
		"builder_a": {
			Builder:              "builder_a",
			FlakeRate:            0.02,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "a",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
					Expiration:          300 * time.Minute,
				},
			},
		},
		"builder_b": {
			Builder:              "builder_b",
			FlakeRate:            0.00,
			NumBuilds:            100,
			AverageBuildDuration: 4 * time.Minute,
			DeviceFootprints: []types.BuilderDeviceFootprint{
				{
					DeviceType:          "b",
					AverageTasks:        1,
					AverageTaskDuration: 30 * time.Second,
					Expiration:          300 * time.Minute,
				},
			},
		},
	}
	testCases := []struct {
		name                        string
		cqAdd                       []CQAddBuilder
		commitQueueAttempts         []types.CommitQueueAttempt
		expectedWaitingTasks        []types.TestingTask
		expectedCommitQueueAttempts []types.CommitQueueAttempt
	}{
		{
			name: "Enqueues no subtasks if there aren't any CommitQueueAttempts with appropriate timestamp",
			cqAdd: []CQAddBuilder{
				{
					Builder: "builder_a",
				},
				{
					Builder: "builder_b",
				},
			},
			commitQueueAttempts: []types.CommitQueueAttempt{
				{
					StartTime:   currTime.Add(30 * time.Second),
					ConfigGroup: "fuchsia-fuchsia",
				},
			},
			expectedWaitingTasks: []types.TestingTask{},
			expectedCommitQueueAttempts: []types.CommitQueueAttempt{
				{
					StartTime:   currTime.Add(30 * time.Second),
					ConfigGroup: "fuchsia-fuchsia",
				},
			},
		},
		{
			name: "Enqueues subtasks to waitingTasks if there is a CommitQueueAttempt with an appropriate timestamp",
			cqAdd: []CQAddBuilder{
				{
					Builder:     "builder_b",
					ConfigGroup: "fuchsia-fuchsia",
				},
			},
			commitQueueAttempts: []types.CommitQueueAttempt{
				{
					StartTime:   currTime.Add(-30 * time.Second),
					ConfigGroup: "fuchsia-fuchsia",
				},
			},
			expectedWaitingTasks: []types.TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      currTime,
					Duration:        30 * time.Second,
					PendingDuration: 0,
					DeviceType:      "external_b",
					IsTry:           true,
					Expiration:      300 * time.Minute,
				},
			},
			expectedCommitQueueAttempts: []types.CommitQueueAttempt{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cqaCopy := []types.CommitQueueAttempt{}
			for _, attempt := range tc.commitQueueAttempts {
				cqaCopy = append(cqaCopy, attempt)
			}
			waitingTasks := []types.TestingTask{}
			idleBots := map[string]int{
				"a": 0,
				"b": 1,
			}
			sim := Simulator{
				baseline:        false,
				builderProfiles: builderProfiles,
				cqAttempts:      cqaCopy,
				currTime:        currTime,
				cqAdd:           tc.cqAdd,
				idleBots:        idleBots,
				waitingTasks:    waitingTasks,
			}
			sim.processCQAttempts()
			if diff := cmp.Diff(sim.waitingTasks, tc.expectedWaitingTasks); diff != "" {
				t.Fatalf("unexpected output: (-got +want):\n%s", diff)
			}
			if diff := cmp.Diff(sim.cqAttempts, tc.expectedCommitQueueAttempts); diff != "" {
				t.Fatalf("unexpected output: (-got +want):\n%s", diff)
			}
		})
	}
}
