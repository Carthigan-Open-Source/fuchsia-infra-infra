// Copyright 2021 The Fuchsia Authors.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"strings"

	"github.com/maruel/subcommands"

	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/client/authcli"
)

type commonFlags struct {
	subcommands.CommandRunBase
	authFlags authcli.Flags

	parsedAuthOpts auth.Options
}

func (c *commonFlags) Init(authOpts auth.Options) {
	c.authFlags = authcli.Flags{}
	c.authFlags.Register(&c.Flags, authOpts)
}

func (c *commonFlags) Parse() error {
	var err error
	c.parsedAuthOpts, err = c.authFlags.Options()
	return err
}

// parseBinarySizes parses a raw binary_sizes map from JSON to a type-asserted
// map, casting float64 to int64 and removing the ".owner" keys which are not
// meaningful to this tool.
//
// The binary_sizes schema is defined in
// https://chromium.googlesource.com/infra/gerrit-plugins/binary-size/+/HEAD/README.md
// and produced by
// https://fuchsia.googlesource.com/fuchsia/+/refs/heads/main/tools/size_checker.
func parseBinarySizes(binarySizes map[string]interface{}) map[string]int64 {
	parsed := make(map[string]int64)
	for k, v := range binarySizes {
		if strings.HasSuffix(k, ".owner") {
			continue
		}
		parsed[k] = int64(v.(float64))
	}
	return parsed
}
