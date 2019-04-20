// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package fxicfg

import (
	"context"

	"fuchsia.googlesource.com/infra/infra/fxicfg/loaders"
	"go.chromium.org/luci/starlark/starlarkproto"

	luci "go.chromium.org/luci/starlark/interpreter"
	"go.starlark.net/starlark"
)

// Generate executes LUCI's starlark interpreter with Fuchsia-specific packages and
// globals.
func Generate(root, main string) (starlark.StringDict, error) {
	// load("@stdlib//..."): loads packages compiled into this go binary from starlark
	// sources in fxicfg/starlark/stdlib/...
	pkgs := loaders.EmbeddedLoader()

	// load("@proto//..."): loads fuchsia-specific protobuf modules.
	pkgs["proto"] = loaders.ProtoLoader()

	// load("//..."): loads client starlark modules.
	pkgs[luci.MainPkg] = luci.FileSystemLoader(root)

	// Proto predeclared provides builtin LUCI textproto functionality. These are included
	// in the global namespace of all starlark programs.
	predecl := make(starlark.StringDict)
	predecl["proto"] = starlarkproto.ProtoLib()["proto"]

	interp := luci.Interpreter{
		Predeclared: predecl,
		Packages:    pkgs,
	}

	ctx := context.Background()
	if err := interp.Init(ctx); err != nil {
		return nil, err
	}
	return interp.ExecModule(ctx, luci.MainPkg, main)
}
