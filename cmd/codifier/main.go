// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"flag"
	"fmt"
	"log"
)

type cmdLineFlags struct {
	// Make a new CL or amend the previous one?
	amend bool

	// Stop after a given number of successes, if non-zero.
	stopAfter int
}

func setupFlags() cmdLineFlags {
	var f cmdLineFlags
	flag.BoolVar(&f.amend, "amend", false, "Amend the prior CL instead of starting a new one.")
	flag.IntVar(&f.stopAfter, "stop_after", 30, "Stop after a given number of successes, if non-zero..")
	flag.Parse()

	if f.stopAfter == 0 {
		log.Println(" [stop_after = 0] No stop limit")
	} else {
		log.Printf(" [stop_after = %d] Stopping after %d successful updates", f.stopAfter, f.stopAfter)
	}
	if f.amend {
		log.Println(" [amend = true] Will amend changes to previous commit")
	} else {
		log.Println(" [amend = false] Will create new commit message")
	}
	return f
}

// TODO(gboone@): During the code review process, main() will be updated to show
// increasing demos of the partially submitted code.
func main() {
	setupFlags() // Later, we'll use the returned flags.

	fmt.Println(flattenString("CodifierCodifierCodifierCodifierCodifierCodifierCodifierCodifierCodifier", 50))
}
