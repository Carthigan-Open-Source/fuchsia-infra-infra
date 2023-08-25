// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package cipd

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestDeferredSteps(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		want         []DeferredStep
		wantMismatch bool
	}{
		{
			name: "Multiple steps should parse",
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
			want: []DeferredStep{
				{
					Name:        "My First Step",
					Command:     []string{"curl", "-v", "google.com"},
					Environment: map[string]string{"USER": "cflewis", "CURL_SSL_BACKEND": "OpenSSL"},
				},
				{
					Name:    "My Second Step",
					Command: []string{"curl", "example.com"},
				},
			},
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
			want: []DeferredStep{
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
				t.Errorf("got %+v, want %+v", steps, test.want)
			}
		})
	}
}
