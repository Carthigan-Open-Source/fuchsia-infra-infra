// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package bcid

// These tests use the GO_WANT_HELPER_PROCESS pattern that was used by os.exec until
// it was refactored to something more complex.
// Multiple tutorials about how it works are online,
// e.g. https://pliutau.com/how_to_mock_exec_command/ and
// https://npf.io/2015/06/testing-exec-command/

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type AttestCommander struct{}

func (c *AttestCommander) CombinedOutput() ([]byte, error) {
	cs := []string{"-test.run=TestAttestOutput", "--"}
	cs = append(cs, "help")
	cmd := exec.CommandContext(context.Background(), os.Args[0], cs...)
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
	out, err := cmd.CombinedOutput()
	return out, err
}

const testOutput = "Usage: attestation_tool <flags> <subcommand> <subcommand args>"

func TestAttestOutput(t *testing.T) {
	t.Helper()
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// If GOCOVERDIR is not set on the builder (which executes Go using -cover),
	// it complains and stdout is polluted with the error. This then fails out the test.
	// Coverage isn't really important here, so just set the envvar to a sink.
	dir, err := os.MkdirTemp("", "")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	os.Setenv("GOCOVERDIR", dir)
	defer os.Exit(0)
	fmt.Println(testOutput)
}

func TestAttest(t *testing.T) {
	commander := AttestCommander{}
	out, _ := attestWithCommander(context.Background(), &commander, strings.NewReader("foo"), "testKey")
	if !cmp.Equal(strings.TrimSpace(string(out)), strings.TrimSpace(testOutput)) {
		t.Errorf("want %q, got %q", testOutput, string(out))
	}
}
