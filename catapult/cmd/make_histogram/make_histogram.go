// Copyright 2017 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
//
// Converts Fuchsia benchmark output to a catapult HistogramSet.
//
// See https://github.com/catapult-project/catapult/blob/master/docs/histogram-set-json-format.md
// for more information on the format.
//
// The HistogramSet output by this program should be used as input to
// catapult's add_reserved_diagnostics script. The output of which is a
// HistogramSet with additional diagnostics, suitable for sending to the
// catapult dashboard.

package main

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"os"

	"fuchsia.googlesource.com/testing/catapult"
	schema "fuchsia.googlesource.com/testing/catapult/schema/v1"
)

func usage() {
	fmt.Println("Usage: make_histogram <input-file>")
}

func main() {
	if len(os.Args) != 2 {
		usage()
		return
	}

	var variants struct {
		Variants []schema.Variant `json:"variants"`
	}

	blob, err := ioutil.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	if err := json.Unmarshal(blob, &variants); err != nil {
		log.Fatal(err)
	}

	js, err := json.Marshal(catapult.ConvertVariantsToHistograms(variants.Variants))
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(string(js))
}
