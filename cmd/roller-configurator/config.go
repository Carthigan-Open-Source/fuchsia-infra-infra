// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"os"

	"go.fuchsia.dev/infra/cmd/roller-configurator/proto"
	"google.golang.org/protobuf/encoding/prototext"
)

func readConfig(path string) (*proto.Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var res proto.Config
	if err := prototext.Unmarshal(b, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
