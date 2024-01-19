// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package main

import (
	"errors"
	"flag"
)

type baseCmd struct {
	resultPath string
	jsonInput  string
	jsonOutput string
}

func (b *baseCmd) SetFlags(f *flag.FlagSet) {
	f.StringVar(&b.resultPath, "result_path", "", "path to where json result file should be written")
	f.StringVar(&b.jsonInput, "json-input", "", "Path to JSON inputs.")
	f.StringVar(&b.jsonOutput, "json-output", "", "Path to output results.")
}

func (b *baseCmd) checkSuperproject() error {
	if b.jsonInput == "" {
		return errors.New("json-input flag is required")
	}
	return nil
}
