// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// TODO(b/299967645): Test errors, not just happy path.
package bcid

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	spb "github.com/in-toto/attestation/go/v1"
	"go.chromium.org/luci/common/logging/gologger"
)

const testKeyID = "projects/fuchsia-bcid-dev/locations/global/keyRings/tests/cryptoKeys/recipe_wrapper_attestation_signer/cryptoKeyVersions/1"

// This is read from a test data file because the line length is enormous.
var fakeInTotoOutput []byte

func ctx() context.Context {
	ctx := context.Background()

	if testing.Verbose() {
		return gologger.StdConfig.Use(ctx)
	}
	return ctx
}

type testAttestCommander struct{}

func (c *testAttestCommander) CombinedOutput(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
	if args[0] != "sign_intoto_statement" {
		panic("only sign_intoto_statement is supported")
	}
	return fakeInTotoOutput, nil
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
	stmt, err := NewStmt(&subject{name: "fuchsia/sdk/core/linux-amd64", data: strings.NewReader("")})
	if err != nil {
		t.Fatalf("can't initialize statement")
	}

	out, err := attestWithCommander(ctx, commander(t, ctx), stmt, testKeyID)
	if err != nil {
		t.Fatalf("attestWithCommander() error %v, want nil error", err)
	}
	itt, err := UnmarshalBundle(bytes.NewReader(out))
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

func fakeZip(t *testing.T, buf *bytes.Buffer, data string) *zip.Writer {
	w := zip.NewWriter(buf)
	f, err := w.Create(data)
	if err != nil {
		t.Fatalf("can't add to zip: %v", err)
	}
	_, err = f.Write([]byte("bar"))
	if err != nil {
		t.Fatalf("can't write to zip: %v", err)
	}
	return w
}

// CIPD packages are zip files so that functionality needs its own test.
func TestNewStmtWithZip(t *testing.T) {
	buf := new(bytes.Buffer)
	// Note that changing these input values will change the expected SHA and fail the test.
	w := fakeZip(t, buf, "foo")
	if err := w.Close(); err != nil {
		t.Fatalf("can't close writer to zip: %v", err)
	}

	const name = "alice/bob.pkg"
	stmt, err := NewStmt(&subject{
		name: name,
		data: buf,
	})
	if err != nil {
		t.Errorf("got %q, want nil err", err)
	}

	want := &spb.Statement{
		Type:          StmtType,
		PredicateType: PredicateType,
		Subject: []*spb.ResourceDescriptor{
			{
				Name: name,
				Digest: map[string]string{
					"sha256": "69bedde1f9c6fdc55debf4528e2204b63d68951d384f49b4b8c2c906da8e5dc0",
				},
			},
		},
	}
	if diff := cmp.Diff(stmt, want,
		// Predicate is a bunch of dynamically typed values.
		// It's a pain to write a comparer for this, so just ignore it and make sure
		// it's not nil.
		cmpopts.IgnoreFields(spb.Statement{}, "Predicate"),
		cmpopts.IgnoreUnexported(spb.Statement{}),
		cmpopts.IgnoreUnexported(spb.ResourceDescriptor{})); diff != "" || stmt.Predicate == nil {
		t.Errorf("got diff, want no diff: Diff:\n%v", diff)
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
	fakeInTotoOutput = mustRead("testdata/in-toto-output.json")

	os.Exit(m.Run())
}
