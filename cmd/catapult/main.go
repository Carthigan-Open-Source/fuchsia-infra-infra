// Copyright 2017 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"io/ioutil"
	"os"

	"github.com/google/subcommands"
)

func main() {
	subcommands.Register(&MakeHistogramCommand{
		ReadFile:  ioutil.ReadFile,
		WriteFile: ioutil.WriteFile,
	}, "")
	subcommands.Register(&UploadCommand{}, "")

	flag.Parse()
	os.Exit(int(subcommands.Execute(context.Background())))
}
