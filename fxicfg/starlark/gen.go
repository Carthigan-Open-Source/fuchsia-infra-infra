// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package stdlib

// Generate Go code from the Starlark stdlib.
//
//go:generate go install go.chromium.org/luci/tools/cmd/assets
//go:generate assets -ext *.star
