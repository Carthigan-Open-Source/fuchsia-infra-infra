// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package checkout

import (
	"net/url"
	"testing"

	buildbucketpb "go.chromium.org/luci/buildbucket/proto"
)

func TestNewCheckoutStrategy(t *testing.T) {
	tests := []struct {
		// A name for this test case.
		name string

		// The integratoin repo URL.
		integrationURL url.URL

		// The Buildbucket build input.
		input buildbucketpb.Build_Input

		// The name of the expected strategy.
		expectedStrategyName string

		// Whether to expect an error
		expectErr bool
	}{
		{
			name: "gerrit change is not for the integration project",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia-review.googlesource.com",
				Path:   "/integration",
			},
			input: buildbucketpb.Build_Input{
				GerritChanges: []*buildbucketpb.GerritChange{{
					Host:    "fuchsia.googlesource.com",
					Project: "fuchsia",
				}},
			},
			expectedStrategyName: "CheckoutHead",
		},
		{
			name: "gerrit change is for the integration project",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia.googlesource.com",
				Path:   "/integration",
			},
			input: buildbucketpb.Build_Input{
				GerritChanges: []*buildbucketpb.GerritChange{{
					Host:    "fuchsia.googlesource.com",
					Project: "integration",
				}},
			},
			expectedStrategyName: "CheckoutChange",
		},
		{
			name: "gitiles commit is not for the integration project",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia.googlesource.com",
				Path:   "/integration",
			},
			input: buildbucketpb.Build_Input{
				GitilesCommit: &buildbucketpb.GitilesCommit{
					Host:    "fuchsia.googlesource.com",
					Project: "tools",
				},
			},
			expectedStrategyName: "CheckoutHead",
		},
		{
			name: "gitiles commit is for the integration project",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia.googlesource.com",
				Path:   "/integration",
			},
			input: buildbucketpb.Build_Input{
				GitilesCommit: &buildbucketpb.GitilesCommit{
					Host:    "fuchsia.googlesource.com",
					Project: "integration",
				},
			},
			expectedStrategyName: "CheckoutCommit",
		},

		// Cases where errors are expected.

		{
			name: "Buildbucket build input has no gitiles commit or gerrit change",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia.googlesource.com",
				Path:   "/integration",
			},
			input:     buildbucketpb.Build_Input{},
			expectErr: true,
		},
		{
			name: "integrationURL has no scheme",
			integrationURL: url.URL{
				Scheme: "https",
				Host:   "fuchsia.googlesource.com",
				Path:   "/integration",
			},
			input:     buildbucketpb.Build_Input{},
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			strategy, err := newStrategy(tt.input, tt.integrationURL)
			switch {
			case err != nil && !tt.expectErr:
				t.Errorf("unexpected error: %v", err)
				return
			case err == nil && tt.expectErr:
				t.Errorf("wanted an error but got %v", strategy.Name())
				return
			case err != nil && tt.expectErr:
				return
			}

			expected := tt.expectedStrategyName
			actual := strategy.Name()
			if expected != actual {
				t.Errorf("wanted %v got %v", expected, actual)
			}
		})
	}
}

func TestGitilesChangeRef(t *testing.T) {
	test := []struct {
		name     string
		change   buildbucketpb.GerritChange
		expected string
	}{
		{
			name: "change no. < 10",
			change: buildbucketpb.GerritChange{
				Change:   9,
				Patchset: 6,
			},
			expected: "refs/changes/09/9/6",
		},
		{
			name: "change no. >= 10",
			change: buildbucketpb.GerritChange{
				Change:   56,
				Patchset: 6,
			},
			expected: "refs/changes/56/56/6",
		},
		{
			name: "change no. >= 100",
			change: buildbucketpb.GerritChange{
				Change:   754,
				Patchset: 6,
			},
			expected: "refs/changes/54/754/6",
		},
		{
			name: "change no. >= 1000",
			change: buildbucketpb.GerritChange{
				Change:   97643,
				Patchset: 6,
			},
			expected: "refs/changes/43/97643/6",
		},
	}

	for _, tt := range test {
		t.Run(tt.name, func(t *testing.T) {
			actual := gitilesChangeRef(tt.change)
			if tt.expected != actual {
				t.Errorf("wanted:%v got %v", tt.expected, actual)
			}
		})
	}
}
