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
	endTime := startTime.Add(10 * time.Minute)
	idleBots := map[string]int{"a": 3, "b": 1}

	testCases := []struct {
		name     string
		cmd      *simulateCmd
		taskRuns []TestingTask
		expected map[string]time.Duration
	}{
		{
			"Handles input of length 0 for taskRuns",
			&simulateCmd{},
			[]TestingTask{},
			map[string]time.Duration{},
		},
		{
			"Returns nonzero waitingTimes with limited worker bandwidth",
			&simulateCmd{},
			[]TestingTask{
				// name | start | duration | historicalPending | deviceType | isTry
				{"builder_b", startTime.Add(30 * time.Second), 6 * time.Minute, 0, "b", true},
				{"builder_b", startTime.Add(45 * time.Second), 1 * time.Minute, 0, "b", true},
				{"builder_a", startTime.Add(60 * time.Second), 6 * time.Minute, 0, "a", false},
			},
			map[string]time.Duration{"b": 5*time.Minute + 45*time.Second},
		},
		{
			"Can remove runs using cqRemove",
			&simulateCmd{
				commonFlags{},                             // commonFlags
				flagutil.RepeatedStringValue{},            // cqAdd
				flagutil.RepeatedStringValue{"builder_b"}, // cqRemove
				flagutil.RepeatedStringValue{},            // ciAdd
				flagutil.RepeatedStringValue{},            // ciRemove
			},
			[]TestingTask{
				// name | start | duration | historicalPending | deviceType | isTry
				{"builder_b", startTime, 10 * time.Minute, 0, "b", false},
				{"builder_b", startTime, 10 * time.Minute, 0, "b", true},
				{"builder_b", startTime, 10 * time.Minute, 0, "b", true},
			},
			map[string]time.Duration{},
		},
		{
			"Can remove runs using ciRemove",
			&simulateCmd{
				commonFlags{},                             // commonFlags
				flagutil.RepeatedStringValue{},            // cqAdd
				flagutil.RepeatedStringValue{},            // cqRemove
				flagutil.RepeatedStringValue{},            // ciAdd
				flagutil.RepeatedStringValue{"builder_b"}, // ciRemove
			},
			[]TestingTask{
				{"builder_b", startTime, 10 * time.Minute, 0, "b", true},
				{"builder_b", startTime, 10 * time.Minute, 0, "b", false},
				{"builder_b", startTime, 10 * time.Minute, 0, "b", false},
			},
			map[string]time.Duration{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			res := tc.cmd.simulate(
				startTime,
				endTime,
				idleBots,
				tc.taskRuns,
				false,
			)
			if !reflect.DeepEqual(res.waitingTimes, tc.expected) {
				t.Fatalf("unexpected output:  got %v, wanted %v\n", res.waitingTimes, tc.expected)
			}
		})
	}
}
