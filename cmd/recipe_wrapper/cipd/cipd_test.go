// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package cipd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.fuchsia.dev/infra/cmd/recipe_wrapper/bcid"
)

func TestDeferredSteps(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		want         []*DeferredStep
		wantMismatch bool
	}{
		{
			name: "One step should parse",
			input: `
		{
			"_timestamp": "1234",
			"name": "My First Step",
			"command": ["curl", "-v", "google.com"],
			"environment": {
				"USER": "cflewis",
				"CURL_SSL_BACKEND": "OpenSSL"
			}
		}
`,
			want: []*DeferredStep{
				{
					Name:        "My First Step",
					Command:     []string{"curl", "-v", "google.com"},
					Environment: map[string]string{"USER": "cflewis", "CURL_SSL_BACKEND": "OpenSSL"},
				},
			},
		},
		{
			// Only one step in a file is valid.
			name: "Multiple steps shouldn't parse",
			input: `
{
	"steps": [
		{
			"_timestamp": "1234",
			"name": "My First Step",
			"command": ["curl", "-v", "google.com"],
			"environment": {
				"USER": "cflewis",
				"CURL_SSL_BACKEND": "OpenSSL"
			}
		},
		{
			"_timestamp": "5678",
			"name": "My Second Step",
			"command": ["curl", "example.com"]
		}
	]
}
`,
			wantMismatch: true,
		},
		{
			name: "Mismatched JSON should return an error",
			input: `
{
	"steps": [
		{
			"_timestamp": "1234",
			"name": "My First Step",
			"command": ["curl", "-v", "google.com"],
			"environment": {
				"USER": "cflewis",
				"CURL_SSL_BACKEND": "OpenSSL"
			}
		}
	]
}
`,
			want: []*DeferredStep{
				{
					Name:        "My Wrong Step",
					Command:     []string{"curl", "-v", "google.com"},
					Environment: map[string]string{"USER": "cflewis", "CURL_SSL_BACKEND": "OpenSSL"},
				},
			},
			wantMismatch: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			steps, err := ParseDeferredSteps(strings.NewReader(test.input))
			if err != nil {
				t.Fatalf("got %v, want nil error", err)
			}

			if cmp.Equal(steps, test.want) && test.wantMismatch {
				t.Errorf("got %+v, want mismatch with %+v", steps, test.want)
			}
			if !cmp.Equal(steps, test.want) && !test.wantMismatch {
				var stepStrs []string
				for _, step := range steps {
					stepStrs = append(stepStrs, fmt.Sprintf("%+v", step))
				}

				t.Errorf("got %+v, want %+v", strings.Join(stepStrs, ","), test.want)
			}
		})
	}
}

func TestRegisteredPkgs(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("can't get working directory: %v", err)
	}
	tests := []struct {
		name  string
		steps []*DeferredStep
		want  []string
	}{
		{
			name: "Multiple registers should return multiple paths",
			steps: []*DeferredStep{
				{
					Command: []string{"cipd", "--help"},
				},
				{
					Command: []string{"cipd", "pkg-register", "foo"},
				},
				{
					Command: []string{"cipd", "pkg-deploy", "foo"},
				},
				{
					Command: []string{"cipd", "pkg-register", "./pkg/bar.pkg"},
				},
				// ~ does not work here. Go does not expand it, rather the shell does.
				// See https://stackoverflow.com/q/17609732
				{
					Command: []string{"cipd", "pkg-register", "/home/cflewis/.local/bin/baz"},
				},
			},
			want: []string{
				filepath.Join(wd, "foo"),
				filepath.Join(wd, "pkg/bar.pkg"),
				"/home/cflewis/.local/bin/baz",
			},
		},
		{
			name: "No register should return an empty slice",
			steps: []*DeferredStep{
				{
					Command: []string{"cipd", "--help"},
				},
				{
					Command: []string{"cipd", "pkg-deploy", "foo"},
				},
			},
		},
		{
			name: "No steps should return an empty slice",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if diff := cmp.Diff(RegisteredPkgs(test.steps), test.want); diff != "" {
				t.Errorf("got diff: %v", diff)
			}
		})
	}
}

func TestAttestPkgs(t *testing.T) {
	_, pathErr := exec.LookPath("attestation_tool")
	if testing.Short() || pathErr != nil {
		t.Skip("no attestation_tool or test ran with -short, skipping")
	}
	tmpfile, err := os.CreateTemp("", "cipd_test")
	if err != nil {
		t.Fatalf("can't create tempfile: %v", err)
	}

	stmtBundles, errs := AttestPkgs([]*DeferredStep{
		{
			Command: []string{"cipd", "pkg-register", tmpfile.Name()},
		},
	}, bcid.TestKeyID)
	if errs != nil {
		t.Errorf("got errors: %+v, want nil error", errs)
	}

	for _, sb := range stmtBundles {
		// A real invocation of the attestation_tool is non-deterministic because it appears
		// to rely on the clock time as an input.
		// Instead of relying on the data itself, just check that the data was formatted as
		// expected. This validates that attestation_tool did work.
		if sb.Statement.GetSubject()[0].GetName() != tmpfile.Name() ||
			sb.Bundle.ContentType != "application/vnd.in-toto+json" ||
			sb.Bundle.Signatures[0].KeyID != "gcpkms://"+bcid.TestKeyID || sb.Bundle.Signatures[0].Sig == "" {
			t.Errorf("InToto struct did not follow expected format\nContentType = %q\nKey ID = %q\nSig = %q",
				sb.Bundle.ContentType, sb.Bundle.Signatures[0].KeyID, sb.Bundle.Signatures[0].Sig)
		}
	}
}
