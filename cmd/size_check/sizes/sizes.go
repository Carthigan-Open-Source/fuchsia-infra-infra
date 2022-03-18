// Copyright 2022 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package sizes

import (
	"strings"
)

// Parse parses a raw binary_sizes map from JSON to a type-asserted map, casting
// float64 to int64 and removing the ".owner" keys which are not meaningful to
// our tools.
//
// The binary_sizes schema is defined in
// https://chromium.googlesource.com/infra/gerrit-plugins/binary-size/+/HEAD/README.md.
func Parse(raw map[string]interface{}) map[string]int64 {
	parsed := make(map[string]int64)
	for k, v := range raw {
		if strings.HasSuffix(k, ".owner") {
			continue
		}
		parsed[k] = int64(v.(float64))
	}
	return parsed
}
