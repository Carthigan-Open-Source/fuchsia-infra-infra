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
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type testAttestCommander struct{}

const generateOutput = `error in cmd validation: input filename is required

synopsis: generate a BCID provenance attestation (output) using the provided input, kms type, and key path.
usage: generate --input=<input_filename:required>
	--output=<output_filename:required>
	--key_id=<key_id:required>
	--artifact_dir=<artifact_dir:optional>
	--generate_core_provenance=<true|false:optional>
	--generate_slsa_provenance=<true|false:optional>
`

func (c *testAttestCommander) CombinedOutput(ctx context.Context, args ...string) ([]byte, error) {
	if args[0] != "generate" {
		panic("only generate test is supported")
	}

	cs := []string{"-test.run=TestAttestOutput", "--"}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...)
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1", "GOCOVERDIR=" + os.Getenv("GOCOVERDIR")}
	out, err := cmd.CombinedOutput()
	return out, err
}

// commander chooses a real version of `attestation_tool` if it is available and the test
// isn't running in t.Short. Otherwise, returns a stubbed outputer.
func commander(t *testing.T, ctx context.Context, args ...string) CombinedOutputer {
	t.Helper()

	// TODO(cflewis): Find a way to make this work on a LUCI builder.
	// Tools on LUCI usually aren't provided inside a path but via
	// argument/envvar.
	_, pathErr := exec.LookPath("attestation_tool")
	// Check that the test isn't running in a sandbox.
	resp, _ := http.Get("https://example.com")

	if !testing.Short() && pathErr == nil && resp.StatusCode == http.StatusOK {
		return &attestCommander{}
	}

	return &testAttestCommander{}
}

func TestAttestOutput(t *testing.T) {
	t.Helper()
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}

	// dir, err := os.MkdirTemp("", "")
	// if err != nil {
	// 	panic(err)
	// }
	// defer os.RemoveAll(dir)
	// // If GOCOVERDIR is not set on the LUCI builder (which executes Go using -cover),
	// // it complains and stdout is polluted with the error. This then fails out the test.
	// // Coverage isn't really important here, so just set the envvar to a sink.
	// os.Setenv("GOCOVERDIR", dir)
	defer os.Exit(0)
	fmt.Printf("%v", generateOutput)
}

func TestAttest(t *testing.T) {
	ctx := context.Background()

	want := strings.TrimSpace(generateOutput)
	out, _ := attestWithCommander(ctx, commander(t, ctx), strings.NewReader("foo"), "testKey")
	trimOut := strings.TrimSpace(string(out))
	if !cmp.Equal(trimOut, want) {
		t.Errorf("got %q, want %q", trimOut, want)
	}
}
