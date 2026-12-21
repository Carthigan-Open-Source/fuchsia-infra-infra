// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package scrub includes utilities to scrub out substrings which should be
// ignored for correlation purposes.
package scrub

import (
	"fmt"
	"regexp"
	"strings"
)

// Options configures which autocorrelator annotations to scrub from a build's
// summary markdown before similarity comparison.
type Options struct {
	// Legacy bounded section markers (`header\n...\nfooter\n`).
	Header string
	Footer string
	// New layout markers: a leading single-line banner starting with
	// BannerPrefix and a trailing section starting at SuffixHeader.
	BannerPrefix string
	SuffixHeader string
}

// Scrub removes configured autocorrelator annotations from src.
// Legacy bounded sections are scrubbed before banner/suffix stripping so
// callers can pass both legacy and new markers simultaneously during a format
// transition.
func Scrub(src string, opts Options) string {
	src = ScrubSection(src, opts.Header, opts.Footer)
	src = ScrubBanner(src, opts.BannerPrefix)
	src = ScrubTrailingSection(src, opts.SuffixHeader)
	return src
}

// ScrubSection scrubs any characters including newlines which are wrapped
// by the given header and footer.
func ScrubSection(src, header, footer string) string {
	if header == "" || footer == "" {
		return src
	}
	re := regexp.MustCompile(fmt.Sprintf("%s\n(?s).+\n%s\n", regexp.QuoteMeta(header), regexp.QuoteMeta(footer)))
	return re.ReplaceAllString(src, "")
}

// ScrubBanner removes a leading single-line banner starting with prefix along
// with any immediately following blank lines.
func ScrubBanner(src, prefix string) string {
	if prefix == "" || !strings.HasPrefix(src, prefix) {
		return src
	}
	idx := strings.IndexByte(src, '\n')
	if idx == -1 {
		return ""
	}
	return strings.TrimLeft(src[idx+1:], "\n")
}

// ScrubTrailingSection removes a trailing section starting at the last
// standalone line matching header through the end of src, along with any
// immediately preceding newlines.
func ScrubTrailingSection(src, header string) string {
	if header == "" {
		return src
	}
	marker := "\n" + header
	searchEnd := len(src)
	for {
		idx := strings.LastIndex(src[:searchEnd], marker)
		if idx == -1 {
			if src == header || strings.HasPrefix(src, header+"\n") {
				return ""
			}
			return src
		}
		after := idx + len(marker)
		if after == len(src) || src[after] == '\n' {
			return strings.TrimRight(src[:idx], "\n")
		}
		searchEnd = idx
	}
}
