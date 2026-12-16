// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package gerrit

import (
	"net/url"
	"testing"
)

func TestResolveChangeUrl(t *testing.T) {
	t.Parallel()
	var tests = []struct {
		input            string
		expectedErr      bool
		expectedHost     string
		expectedChangeId int64
	}{
		{
			"fxr/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"go/123456",
			true,
			"",
			0,
		},
		{
			"go/fxr/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"http://fxr/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"http://go/fxr/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"tqr/123456",
			false,
			"turquoise-internal-review.googlesource.com",
			int64(123456),
		},
		{
			"fuchsia-review.googlesource.com/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"fuchsia-review.googlesource.com/Iaabbccddee",
			true,
			"fuchsia-review.googlesource.com",
			0,
		},
		{
			"fxr/Iaabbccddee",
			true,
			"fuchsia-review.googlesource.com",
			0,
		},
		{
			"https://fuchsia-review.googlesource.com/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"https://fuchsia-review.googlesource.com/c/fuchsia/+/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"https://fuchsia-review.googlesource.com/c/fuchsia/+/123456/",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"https://turquoise-internal-review.git.corp.google.com/c/integration/+/123456",
			false,
			"turquoise-internal-review.googlesource.com",
			int64(123456),
		},
		{
			"fxrev.dev/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
		{
			"https://fxrev.dev/123456",
			false,
			"fuchsia-review.googlesource.com",
			int64(123456),
		},
	}
	for _, test := range tests {
		input, err := url.Parse(test.input)
		if err != nil {
			t.Error("Could not parse input URL")
		}
		host, changeId, err := ResolveChangeUrl(input)
		if err == nil {
			if test.expectedErr {
				t.Errorf("Expected error, got nil")
			}
		} else if !test.expectedErr {
			t.Errorf("Got unexpected err %v", err)
		}
		if host != test.expectedHost {
			t.Errorf("\nInput: %s\nExpected: %s\nActual: %s\n", input, test.expectedHost, host)
		}
		if changeId != test.expectedChangeId {
			t.Errorf("\nInput: %s\nExpected: %d\nActual: %d\n", input, test.expectedChangeId, changeId)
		}
	}
}
