// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package scrub

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestScrubSection(t *testing.T) {
	t.Parallel()

	var tests = []struct {
		src      string
		header   string
		footer   string
		expected string
	}{
		{
			src:      "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
			header:   "HEADER",
			footer:   "FOOTER",
			expected: "FAILED: binary exe.unstripped\nerror details",
		},
		{
			src:      "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
			header:   "",
			footer:   "",
			expected: "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
		},
	}

	for _, test := range tests {
		if diff := cmp.Diff(test.expected, ScrubSection(test.src, test.header, test.footer)); diff != "" {
			t.Fatalf("different (-want +got):\n%s", diff)
		}
	}
}
