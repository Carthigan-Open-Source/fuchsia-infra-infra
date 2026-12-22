#!/bin/bash
# Copyright 2023 The Fuchsia Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license that can be
# found in the LICENSE file.

set -x

./gen.sh
LUCIEXE_FAKEBUILD=test/build.json go run -mod=vendor *.go run
