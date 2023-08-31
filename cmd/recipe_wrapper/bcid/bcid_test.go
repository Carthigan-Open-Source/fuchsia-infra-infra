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
	"strings"
	"testing"

	"go.chromium.org/luci/common/logging/gologger"
)

const testKeyID = "projects/fuchsia-bcid-dev/locations/global/keyRings/tests/cryptoKeys/recipe_wrapper_attestation_signer/cryptoKeyVersions/1"

// This is read from a test data file because the line length is enormous.
var fakeSLSA []byte

// TODO(b/298073152): Make this test data look like what is intended for Fuchsia.
const fakeBCIDConfig = `{
  "type": "//bcid.corp.google.com/attestations/core-provenance/v1",
  "subject": {
    "sha256": "2e290049efd49402c246e07667350c5907f17e85a0bd314312f2df83a601354a"
  },
  "payload": {
    "builder": {
      "id": "//bcid.corp.google.com/builders/bcid-test"
    },
    "top_level_source": {
      "git_repo": {
        "uri": "https://chromium.googlesource.com/chromium/src.git",
        "branch": "refs/heads/main",
        "commit": "mda39a3ee5e6b4b0d3255bfef95601890afd80709"
      }
    },
    "build_entry_point": {
      "type": "//bcid.corp.google.com/build_entry_point/luci/v1",
      "value": "official/release/diffs_mac"
    },
    "source_complete": false
  }
}`

func ctx() context.Context {
	ctx := context.Background()

	if testing.Verbose() {
		return gologger.StdConfig.Use(ctx)
	}
	return ctx
}

type testAttestCommander struct{}

func (c *testAttestCommander) CombinedOutput(ctx context.Context, args ...string) ([]byte, error) {
	if args[0] != "generate" {
		panic("only generate test is supported")
	}

	var filename string
	for i, arg := range args {
		if arg == "--output" {
			filename = args[i+1]
			break
		}
	}
	if err := os.WriteFile(filename, []byte(fakeSLSA), 0); err != nil {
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

	out, err := attestWithCommander(ctx, commander(t, ctx), strings.NewReader(fakeBCIDConfig), testKeyID)
	if err != nil {
		t.Fatalf("attestWithCommander() error %v, want nil error", err)
	}
	slsa, err := ReadSLSA(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("ReadSLSA() error %v, want nil error", err)
	}

	// A real invocation of the attestation_tool is non-deterministic because it appears
	// to rely on the clock time as an input.
	// Instead of relying on the data itself, just check that the data was formatted as
	// expected. This validates that attestation_tool did work.
	if slsa.JWT.Token == "" || slsa.SLSA.ContentType != "application/vnd.in-toto+json" ||
		slsa.SLSA.Signatures[0].KeyID != "gcpkms://"+testKeyID {
		t.Errorf("SLSA struct did not follow expected format\nJWT = %q\nContentType = %q\nKey ID = %q\n",
			slsa.JWT.Token, slsa.SLSA.ContentType, slsa.SLSA.Signatures[0].KeyID)
	}
}

func TestMain(m *testing.M) {
	f, err := os.Open("testdata/slsa.txt")
	if err != nil {
		fmt.Fprintf(os.Stderr, "unable to open slsa testdata: %v", err)
		os.Exit(1)
	}
	slsa, err := io.ReadAll(f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unable to read slsa testdata: %v", err)
		os.Exit(1)
	}
	fakeSLSA = slsa

	os.Exit(m.Run())
}
