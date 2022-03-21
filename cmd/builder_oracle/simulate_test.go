// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"reflect"
	"testing"
	"time"

	"go.fuchsia.dev/infra/flagutil"
)

func TestSimulate(t *testing.T) {
	// default test vars
	startTime := time.Now()
	endTime := startTime.Add(30 * time.Minute)
	idleBots := map[string]int{"a": 3, "b": 1}
	builderProfiles := map[string]BuilderProfile{
		"builder_a": {
			Builder:              "builder_a",
			FlakeRate:            0.02,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []BuilderDeviceFootprint{
				{
					DeviceType:          "a",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
				},
			},
		},
		"builder_b": {
			Builder:              "builder_b",
			FlakeRate:            0.00,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []BuilderDeviceFootprint{
				{
					DeviceType:          "b",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
				},
			},
		},
	}

	testCases := []struct {
		name     string
		cmd      *simulateCmd
		taskRuns []TestingTask
		expected map[string]time.Duration
	}{
		{
			name:     "Handles input of length 0 for taskRuns",
			cmd:      &simulateCmd{},
			taskRuns: []TestingTask{},
			expected: map[string]time.Duration{},
		},
		{
			name: "Returns nonzero waitingTimes with limited worker bandwidth",
			cmd:  &simulateCmd{},
			taskRuns: []TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime.Add(30 * time.Second),
					Duration:        6 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime.Add(45 * time.Second),
					Duration:        1 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime.Add(60 * time.Second),
					Duration:        6 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "a",
					IsTry:           false,
				},
			},
			expected: map[string]time.Duration{"b": 7*time.Minute + 5*time.Second},
		},
		{
			name: "Can remove runs using cqRemove",
			cmd: &simulateCmd{
				commonFlags: commonFlags{},
				cqAdd:       flagutil.RepeatedStringValue{},
				cqRemove:    flagutil.RepeatedStringValue{"builder_b"},
				ciAdd:       flagutil.RepeatedStringValue{},
				ciRemove:    flagutil.RepeatedStringValue{},
			},
			taskRuns: []TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           false,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
			},
			expected: map[string]time.Duration{},
		},
		{
			name: "Can remove runs using ciRemove",
			cmd: &simulateCmd{
				commonFlags: commonFlags{},
				cqAdd:       flagutil.RepeatedStringValue{},
				cqRemove:    flagutil.RepeatedStringValue{},
				ciAdd:       flagutil.RepeatedStringValue{},
				ciRemove:    flagutil.RepeatedStringValue{"builder_b"},
			},
			taskRuns: []TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           false,
				},
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        10 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           false,
				},
			},
			expected: map[string]time.Duration{},
		},
		{
			name: "Can add runs using ciAdd",
			cmd: &simulateCmd{
				commonFlags: commonFlags{},
				cqAdd:       flagutil.RepeatedStringValue{},
				cqRemove:    flagutil.RepeatedStringValue{},
				ciAdd:       flagutil.RepeatedStringValue{"builder_b"},
				ciRemove:    flagutil.RepeatedStringValue{},
			},
			taskRuns: []TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      startTime,
					Duration:        1 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           true,
				},
			},
			expected: map[string]time.Duration{"b": 2*time.Minute + 20*time.Second},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			res := tc.cmd.simulate(
				startTime,
				endTime,
				idleBots,
				tc.taskRuns,
				builderProfiles,
				false,
			)
			if !reflect.DeepEqual(res.waitingTimes, tc.expected) {
				t.Fatalf("unexpected output:  got %v, wanted %v\n", res.waitingTimes, tc.expected)
			}
		})
	}
}

func TestProcessCiTriggers(t *testing.T) {
	// default test vars
	currTime := time.Now()
	timestepIncrement := 5 * time.Second
	builderProfiles := map[string]BuilderProfile{
		"builder_a": {
			Builder:              "builder_a",
			FlakeRate:            0.02,
			NumBuilds:            100,
			AverageBuildDuration: 5 * time.Minute,
			DeviceFootprints: []BuilderDeviceFootprint{
				{
					DeviceType:          "a",
					AverageTasks:        1,
					AverageTaskDuration: 1 * time.Minute,
				},
			},
		},
		"builder_b": {
			Builder:              "builder_b",
			FlakeRate:            0.00,
			NumBuilds:            100,
			AverageBuildDuration: 4 * time.Minute,
			DeviceFootprints: []BuilderDeviceFootprint{
				{
					DeviceType:          "b",
					AverageTasks:        1,
					AverageTaskDuration: 30 * time.Second,
				},
			},
		},
	}

	testCases := []struct {
		name                    string
		ciTriggers              map[string]time.Duration
		expectedRunningBuilders []TestingTask
		expectedWaitingBuilders []TestingTask
		expectedCiTriggers      map[string]time.Duration
	}{
		{
			name: "Enqueues no subtasks if no triggers are ready",
			ciTriggers: map[string]time.Duration{
				"builder_a": 20 * time.Second,
				"builder_b": 15 * time.Second,
				"builder_c": 10 * time.Second,
			},
			expectedRunningBuilders: []TestingTask{},
			expectedWaitingBuilders: []TestingTask{},
			expectedCiTriggers: map[string]time.Duration{
				"builder_a": 15 * time.Second,
				"builder_b": 10 * time.Second,
				"builder_c": 5 * time.Second,
			},
		},
		{
			name: "Enqueues to waitingBuilders if there are no available bots",
			ciTriggers: map[string]time.Duration{
				"builder_a": 0 * time.Second,
				"builder_b": 15 * time.Second,
				"builder_c": 10 * time.Second,
			},
			expectedRunningBuilders: []TestingTask{},
			expectedWaitingBuilders: []TestingTask{
				{
					Builder:         "builder_a",
					CreateTime:      currTime,
					Duration:        1 * time.Minute,
					PendingDuration: 0,
					DeviceType:      "a",
					IsTry:           false,
				},
			},
			expectedCiTriggers: map[string]time.Duration{
				"builder_a": 5 * time.Minute,
				"builder_b": 10 * time.Second,
				"builder_c": 5 * time.Second,
			},
		},
		{
			name: "Enqueues to runningBuilders if there are available bots",
			ciTriggers: map[string]time.Duration{
				"builder_a": 20 * time.Second,
				"builder_b": 0 * time.Second,
				"builder_c": 10 * time.Second,
			},
			expectedRunningBuilders: []TestingTask{
				{
					Builder:         "builder_b",
					CreateTime:      currTime,
					Duration:        30 * time.Second,
					PendingDuration: 0,
					DeviceType:      "b",
					IsTry:           false,
				},
			},
			expectedWaitingBuilders: []TestingTask{},
			expectedCiTriggers: map[string]time.Duration{
				"builder_a": 15 * time.Second,
				"builder_b": 4 * time.Minute,
				"builder_c": 5 * time.Second,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctcopy := map[string]time.Duration{}
			runningBuilders := []TestingTask{}
			waitingBuilders := []TestingTask{}
			idleBots := map[string]int{
				"a": 0,
				"b": 1,
			}
			for k, v := range tc.ciTriggers {
				ctcopy[k] = v
			}
			processCiTriggers(
				ctcopy,
				builderProfiles,
				&runningBuilders,
				&waitingBuilders,
				idleBots,
				timestepIncrement,
				currTime,
			)
			if !reflect.DeepEqual(runningBuilders, tc.expectedRunningBuilders) {
				t.Fatalf("unexpected output:  got %v, wanted %v\n", runningBuilders, tc.expectedRunningBuilders)
			}
			if !reflect.DeepEqual(waitingBuilders, tc.expectedWaitingBuilders) {
				t.Fatalf("unexpected output:  got %v, wanted %v\n", waitingBuilders, tc.expectedWaitingBuilders)
			}
			if !reflect.DeepEqual(ctcopy, tc.expectedCiTriggers) {
				t.Fatalf("unexpected output:  got %v, wanted %v\n", ctcopy, tc.expectedCiTriggers)
			}
		})
	}
}
