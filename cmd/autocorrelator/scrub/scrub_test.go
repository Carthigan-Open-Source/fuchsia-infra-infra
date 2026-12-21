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

	tests := []struct {
		name     string
		src      string
		header   string
		footer   string
		expected string
	}{
		{
			name:     "scrubs bounded section",
			src:      "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
			header:   "HEADER",
			footer:   "FOOTER",
			expected: "FAILED: binary exe.unstripped\nerror details",
		},
		{
			name:     "empty header and footer is a no-op",
			src:      "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
			header:   "",
			footer:   "",
			expected: "FAILED: binary exe.unstripped\nHEADER\ntext to be scrubbed\nmore text to be scrubbed\nFOOTER\nerror details",
		},
		{
			name:     "quotes regex metacharacters",
			src:      "This failure may be a false rejection (foo).\n\nlinks\n\nOriginal failure continues below.\n\nerror details",
			header:   "This failure may be a false rejection (foo).",
			footer:   "Original failure continues below.",
			expected: "\nerror details",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if diff := cmp.Diff(test.expected, ScrubSection(test.src, test.header, test.footer)); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScrubBanner(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		prefix   string
		expected string
	}{
		{
			name:     "scrubs leading banner and blank lines",
			src:      "This failure may be a false rejection (3 similar failures; see links below).\n\nFAILED: obj/foo.o",
			prefix:   "This failure may be a false rejection",
			expected: "FAILED: obj/foo.o",
		},
		{
			name:     "does not match mid-summary line",
			src:      "FAILED: obj/foo.o\nThis failure may be a false rejection (3 similar failures).",
			prefix:   "This failure may be a false rejection",
			expected: "FAILED: obj/foo.o\nThis failure may be a false rejection (3 similar failures).",
		},
		{
			name:     "banner only without trailing newline",
			src:      "This failure may be a false rejection (1 similar failure).",
			prefix:   "This failure may be a false rejection",
			expected: "",
		},
		{
			name:     "empty prefix is a no-op",
			src:      "This failure may be a false rejection.\n\nFAILED: obj/foo.o",
			prefix:   "",
			expected: "This failure may be a false rejection.\n\nFAILED: obj/foo.o",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if diff := cmp.Diff(test.expected, ScrubBanner(test.src, test.prefix)); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScrubTrailingSection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		src      string
		header   string
		expected string
	}{
		{
			name:     "scrubs trailing findings block without trailing newline",
			src:      "FAILED: obj/foo.o\n\nCorrelated failures:\n\nSimilar failures found in try: 0.98 avg similarity in 2 builds\n\n- https://cr-buildbucket.appspot.com/build/123",
			header:   "Correlated failures:",
			expected: "FAILED: obj/foo.o",
		},
		{
			name:     "scrubs trailing findings block even if truncated at bottom",
			src:      "FAILED: obj/foo.o\n\nCorrelated failures:\n\nSimilar failures...\n\nSee full failure message in step details.",
			header:   "Correlated failures:",
			expected: "FAILED: obj/foo.o",
		},
		{
			name:     "header at very end of summary",
			src:      "FAILED: obj/foo.o\n\nCorrelated failures:",
			header:   "Correlated failures:",
			expected: "FAILED: obj/foo.o",
		},
		{
			name:     "ignores non-standalone header match",
			src:      "FAILED: obj/foo.o\nCorrelated failures: none\nSee Correlated failures:",
			header:   "Correlated failures:",
			expected: "FAILED: obj/foo.o\nCorrelated failures: none\nSee Correlated failures:",
		},
		{
			name:     "header at start of summary",
			src:      "Correlated failures:\n\n- https://cr-buildbucket.appspot.com/build/123",
			header:   "Correlated failures:",
			expected: "",
		},
		{
			name:     "header on both first line and later line strips only last occurrence",
			src:      "Correlated failures:\nfirst\n\nCorrelated failures:\nsecond",
			header:   "Correlated failures:",
			expected: "Correlated failures:\nfirst",
		},
		{
			name:     "empty header is a no-op",
			src:      "FAILED: obj/foo.o\n\nCorrelated failures:\n- link",
			header:   "",
			expected: "FAILED: obj/foo.o\n\nCorrelated failures:\n- link",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if diff := cmp.Diff(test.expected, ScrubTrailingSection(test.src, test.header)); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScrubTransition(t *testing.T) {
	t.Parallel()

	opts := Options{
		Header:       "This failure may be a false rejection.",
		Footer:       "Original failure continues below.",
		BannerPrefix: "This failure may be a false rejection",
		SuffixHeader: "Correlated failures:",
	}

	orig := "````\nFAILED: obj/foo.o\nerror: undefined symbol\n````\n\nYou can reproduce this build by running `fx repro 123`"

	tests := []struct {
		name     string
		src      string
		expected string
	}{
		{
			name: "legacy top-block layout",
			src: "This failure may be a false rejection.\n\n" +
				"Similar failures found in try: 0.98 avg similarity in 2 builds\n\n" +
				"- https://cr-buildbucket.appspot.com/build/456\n\n" +
				"Original failure continues below.\n\n" +
				orig,
			expected: "\n" + orig,
		},
		{
			name: "new banner-and-suffix layout",
			src: "This failure may be a false rejection (2 similar failures; see links below).\n\n" +
				orig + "\n\n" +
				"Correlated failures:\n\n" +
				"Similar failures found in try: 0.98 avg similarity in 2 builds\n\n" +
				"- https://cr-buildbucket.appspot.com/build/456",
			expected: orig,
		},
		{
			name:     "plain undecorated summary",
			src:      orig,
			expected: orig,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if diff := cmp.Diff(test.expected, Scrub(test.src, opts)); diff != "" {
				t.Fatalf("different (-want +got):\n%s", diff)
			}
		})
	}
}
