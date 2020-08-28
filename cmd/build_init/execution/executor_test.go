// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package execution

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestExecAllWithRetries(t *testing.T) {
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Fatal(err)
	}
	type command struct {
		cmd             []string
		expectedSuccess bool
		expectedOutput  string
	}
	helloCmd := command{cmd: []string{echo, "hello"}, expectedSuccess: true, expectedOutput: "hello"}
	byeCmd := command{cmd: []string{echo, "bye"}, expectedSuccess: true, expectedOutput: "bye"}
	unknownCmd := command{cmd: []string{"unknownCmd"}, expectedSuccess: false, expectedOutput: "failed to exec cmd"}
	tests := []struct {
		name     string
		cmds     []command
		maxTries int
	}{
		{"All pass", []command{helloCmd, byeCmd}, 3},
		{"Middle command fails", []command{helloCmd, unknownCmd, byeCmd}, 3},
		{"Last command fails", []command{helloCmd, byeCmd, unknownCmd}, 3},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			var stdout, stderr bytes.Buffer
			executor := NewExecutor(&stdout, &stderr, "")
			var cmds [][]string
			var expectedErr bool
			for _, cmd := range test.cmds {
				cmds = append(cmds, cmd.cmd)
				if !cmd.expectedSuccess {
					expectedErr = true
				}
			}
			err := executor.ExecAllWithRetries(ctx, cmds, test.maxTries)
			if expectedErr && err == nil {
				t.Fatal("expected an error but didn't get one.")
			}
			if !expectedErr && err != nil {
				t.Fatalf("failed with error: %v", err)
			}
			encounteredFail := false
			for _, cmd := range test.cmds {
				expectedCount := 0
				if !encounteredFail {
					if cmd.expectedSuccess {
						expectedCount = 1
					} else {
						expectedCount = test.maxTries
						encounteredFail = true
					}
				}
				if count := strings.Count(stdout.String(), cmd.expectedOutput); count != expectedCount {
					t.Fatalf("expected cmd to be run %d times but it ran %d times.", expectedCount, count)
				}
			}
		})
	}
}
