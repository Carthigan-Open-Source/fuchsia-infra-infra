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
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"testing"

	"go.chromium.org/luci/common/logging/gologger"
)

const testKeyID = "projects/fuchsia-bcid-dev/locations/global/keyRings/tests/cryptoKeys/recipe_wrapper_attestation_signer/cryptoKeyVersions/1"

// This is read from a test data file because the line length is enormous.
var fakeInTotoOutput []byte

// This is read from a test data file because it's much easier to write valid JSON this way.
var fakeInTotoInput []byte

func ctx() context.Context {
	ctx := context.Background()

	if testing.Verbose() {
		return gologger.StdConfig.Use(ctx)
	}
	return ctx
}

type testAttestCommander struct{}

func (c *testAttestCommander) CombinedOutput(ctx context.Context, args ...string) ([]byte, error) {
	if args[0] != "sign_intoto_statement" {
		panic("only sign_intoto_statement is supported")
	}

	var filename string
	for i, arg := range args {
		if arg == "--output" {
			filename = args[i+1]
			break
		}
	}
	if err := os.WriteFile(filename, []byte(fakeInTotoOutput), 0); err != nil {
		panic(fmt.Sprintf("can't write to %v: %v", filename, err))
	}

	return nil, nil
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

func TestAttest(t *testing.T) {
	ctx := ctx()

	out, err := attestWithCommander(ctx, commander(t, ctx), bytes.NewReader(fakeInTotoInput), testKeyID)
	if err != nil {
		t.Fatalf("attestWithCommander() error %v, want nil error", err)
	}
	itt, err := ReadInToto(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("ReadIntoto() error %v, want nil error", err)
	}

	// A real invocation of the attestation_tool is non-deterministic because it appears
	// to rely on the clock time as an input.
	// Instead of relying on the data itself, just check that the data was formatted as
	// expected. This validates that attestation_tool did work.
	if itt.ContentType != "application/vnd.in-toto+json" ||
		itt.Signatures[0].KeyID != "gcpkms://"+testKeyID || itt.Signatures[0].Sig == "" {
		t.Errorf("InToto struct did not follow expected format\nContentType = %q\nKey ID = %q\nSig = %q",
			itt.ContentType, itt.Signatures[0].KeyID, itt.Signatures[0].Sig)
	}
}

func mustRead(filename string) []byte {
	f, err := os.Open(filename)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unable to open testdata: %v", err)
		os.Exit(1)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unable to read in-toto testdata: %v", err)
		os.Exit(1)
	}
	return data
}

func TestMain(m *testing.M) {
	fakeInTotoInput = mustRead("testdata/in-toto.json")
	fakeInTotoOutput = mustRead("testdata/in-toto-output.json")

	os.Exit(m.Run())
}
