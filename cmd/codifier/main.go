// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"strings"
	"time"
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

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithStartError() {
	fmt.Println("startCommand() with start error")
	_, _, _, err := startCommand(
		context.Background(),
		"~",
		"a key string",
		"nosuchexecutable", "nosucharg")
	if err != nil {
		log.Printf("  PASS: received expected error on start: %v\n", err)
		return
	}
	log.Println("  FAIL: Did not receive expected error on start")
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithSuccess() {
	fmt.Println("startCommand() with success")
	_, sigC, resC, err := startCommand(
		context.Background(),
		"~",
		"a key string",
		"sleep", "1")
	if err != nil {
		log.Printf("  FAIL: received unexpected error on start: %v\n", err)
		return
	}
	for {
		select {
		case err := <-sigC:
			log.Printf("  FAIL: received unexpected signal: %v\n", err)
			return
		case err := <-resC:
			if err == nil {
				log.Println("  PASS: received exit code 0")
			} else {
				log.Printf("  FAIL: received status: %v\n", err)
			}
			return
		}
	}
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithKeystring() {
	fmt.Println("startCommand() with key string received")
	_, sigC, resC, err := startCommand(
		context.Background(),
		".",
		"startCommandWithKeystring",
		"cat", "main.go")
	if err != nil {
		log.Printf("  FAIL: received unexpected error on start: %v\n", err)
		return
	}
	for {
		select {
		case err := <-sigC:
			if err == nil {
				log.Println("  PASS: spotted keystring")
			} else {
				log.Printf("  FAIL: received unexpected signal: %v\n", err)
			}
			return
		case err := <-resC:
			log.Printf("  FAIL: received status: %v", err)
			return
		}
	}
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithError() {
	fmt.Println("startCommand() with error")
	_, sigC, resC, err := startCommand(
		context.Background(),
		".",
		"a key string",
		"awk", "main.go")
	if err != nil {
		log.Printf("  FAIL: received unexpected error on start: %v\n", err)
		return
	}
	for {
		select {
		case err := <-sigC:
			if err == nil {
				log.Println("  FAIL: spotted keystring")
			} else {
				log.Printf("  PASS: received expected error: %v\n", err)
			}
			return
		case err := <-resC:
			log.Printf("  FAIL: received status: %v", err)
			return
		}
	}
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithContextTimeout() {
	fmt.Println("startCommand() with context timeout")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	_, sigC, resC, err := startCommand(
		ctx,
		".",
		"a key string",
		"sleep", "20")
	if err != nil {
		log.Printf("  FAIL: received unexpected error on start: %v\n", err)
		return
	}
	for {
		select {
		case err := <-sigC:
			if err == nil {
				log.Println("  FAIL: spotted keystring")
			} else {
				log.Printf("  FAIL: received expected error: %v\n", err)
			}
			return
		case err := <-resC:
			if err == nil {
				log.Println("  FAIL: received unexpected exit status 0")
			} else {
				log.Printf("  FAIL: received unexpected signal: %v\n", err)
			}
			return
		case <-ctx.Done():
			if strings.Contains(ctx.Err().Error(), "context deadline exceeded") {
				log.Println("  PASS: received expected error: context deadline exceeded")
			} else {
				log.Printf("  FAIL: context done() with error: %v", ctx.Err().Error())
			}
			return
		}
	}
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func startCommandWithContextCancel() {
	fmt.Println("startCommand() with context cancel")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, sigC, resC, err := startCommand(
		ctx,
		".",
		"a key string",
		"sleep", "20")
	if err != nil {
		log.Printf("  FAIL: received unexpected error on start: %v\n", err)
		return
	}
	for {
		select {
		case <-time.After(2 * time.Second):
			cancel()
		case err := <-sigC:
			if err == nil {
				log.Println("  FAIL: spotted keystring")
			} else {
				log.Printf("  FAIL: received expected error: %v\n", err)
			}
			return
		case err := <-resC:
			if err == nil {
				log.Println("  FAIL: received unexpected exit status 0")
			} else {
				log.Printf("  FAIL: received unexpected signal: %v\n", err)
			}
			return
		case <-ctx.Done():
			if strings.Contains(ctx.Err().Error(), "context canceled") {
				log.Println("  PASS: received expected error: context canceled")
			} else {
				log.Printf("  FAIL: context done() with error: %v", ctx.Err().Error())
			}
			return
		}
	}
}

// TODO(gboone@): Remove this function when the actual main functions are
// submitted for review.
func demoFxTest2Runs() {
	tester := newFxTest("~/fuchsia")
	tester.runTest("host_x64/cmdline-test", true)     // Will pass.
	tester.runTest("/boot/test/intel-hda-test", true) // Will fail b/c hardware required.
}

// TODO(gboone@): During the code review process, main() will be updated to show
// increasing demos of the partially submitted code.
func main() {
	setupFlags() // Later, we'll use the returned flags.

	startCommandWithStartError()
	startCommandWithSuccess()
	startCommandWithKeystring()
	startCommandWithError()
	startCommandWithContextTimeout()
	startCommandWithContextCancel()

	demoFxTest2Runs()
}
