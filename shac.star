# Copyright 2026 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.

"""Shac checks for infra/infra."""

load("@checks-go", "gofmt", "govet")
load("@generic-checks//copyright.star", "copyright")
load("@generic-checks//ifttt.star", "ifttt")

shac.register_check(gofmt)
shac.register_check(govet.with_args(mod = "vendor"))
shac.register_check(copyright.with_args(
    allowed_patterns = [
        r"(?m)^Copyright \d{4} The Fuchsia Authors\.(?: All rights reserved\.)?\n" +
        r"Use of this source code is governed by a BSD-style license that can be\n" +
        r"found in the LICENSE file\.$",
    ],
))
shac.register_check(ifttt)
