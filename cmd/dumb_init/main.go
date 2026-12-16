// Copyright 2024 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// A minimal init process responsible for reaping zombie subprocesses and forwarding signals to
// the invoked subprocess. Behaves ~like PID 1 on linux.

package main

import (
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// reapZombies waits for and reaps all zombie child processes.
func reapZombies(child int) {
	for {
		var status syscall.WaitStatus
		// Wait for any child process (-1) to change state, returning immediately if no child has exited (WNOHANG).
		// On success, the returned pid is the child process that changed state,
		pid, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if err != nil {
			if err == syscall.ECHILD { // No unwaited-for child process exists.
				return
			}
			log.Fatalf("error while waiting for process: %v\n", err)
		}
		// No child process changed state, nothing to reap.
		if pid == 0 {
			return
		}
		// Check whether the exited process is the process with pid `child``.
		if pid == child {
			log.Printf("children exited with status %d\n", status.ExitStatus())
			os.Exit(status.ExitStatus())
		}
	}
}

func main() {
	flag.Parse()
	subcommand := flag.Args()
	if len(subcommand) == 0 {
		log.Printf("Usage: dumb_init -- [subcommand]")
		os.Exit(1)
	}
	cmd := exec.Command(subcommand[0], subcommand[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Start the subcommand.
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}

	// Handle all signals.
	signals := make(chan os.Signal, 1)
	defer close(signals)
	signal.Notify(signals)
	defer signal.Reset()

	for {
		select {
		case signal := <-signals:
			if signal != syscall.SIGCHLD {
				// Forward signal to the subprocess.
				// Note that we do not send the signal to the process group, as we expect the invoked
				// subcommand to handle passing signals to its children. We can do this without worrying
				// about improper handling down the line because we expect dumb_init to be the first
				// process in its process namespace.
				syscall.Kill(cmd.Process.Pid, signal.(syscall.Signal))
			}
		case <-time.After(time.Second):
		}
		// Reap any zombie processes.
		reapZombies(cmd.Process.Pid)
	}
}
