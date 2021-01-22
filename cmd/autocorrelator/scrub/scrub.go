// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package scrub includes utilities to scrub out substrings which should be
// ignored for correlation purposes.
package scrub

import (
	"fmt"
	"regexp"
)

// SectionScrubber scrubs any characters including newlines which are wrapped
// by the given header and footer.
func ScrubSection(src, header, footer string) string {
	re := regexp.MustCompile(fmt.Sprintf("%s\n(?s).+\n%s\n", header, footer))
	return re.ReplaceAllString(src, "")
}
