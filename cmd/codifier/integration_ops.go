// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"strings"
)

// GNFormat calls `gn format` on the stored list of changed files.
func (p *Proc) GNFormat() *Proc {
	if p == nil {
		log.Println("  GNFormat() error: nil receiver")
		return nil
	}
	if p.changedFiles == nil {
		log.Println("  GNFormat(): no changed files to formats")
		return p
	}
	args := append([]string{"format"}, p.changedFiles...)
	if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "gn", args...); err != nil {
		log.Printf("  GNFormat() error: %v", err)
		return p
	}
	log.Println("GNFormat() success")
	return p
}

// build executes GN commands to build the current Fuchsia repo.
func (p *Proc) build() *Proc {
	if p == nil {
		log.Println("  build() error: nil receiver")
		return nil
	}
	if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "fx", "build"); err != nil {
		log.Printf("  build() error: %v", err)
		p.buildSuccess = false
		return p
	}
	log.Println("***************************************************************")
	log.Println(" build() success")
	log.Println("***************************************************************")
	p.buildSuccess = true
	return p
}

// Why git integration? Codifier makes changes to gn build files then checks if
// the changes build and pass tests. If successful, the tool continues. A
// complication, however, is determining which changes to undo in the event of a
// build or test failure. The problem is further complicated by subsequent
// changes to previously successfully-changed files. Codifier uses git to ensure
// that after each iteration, we have a successful change or the unsuccessful
// changes are reset but only for that iteration. An additional benefit is that
// when done, the user has a ready-to-upload CL with all of the successful
// changes.

// restoreOnFail executes Git commands to revert unstaged changes made by
// Codifier.
func (p *Proc) restoreOnFail() *Proc {
	if p == nil {
		log.Println("  restoreOnFail() error: nil receiver")
		return nil
	}
	if p.buildSuccess && p.testSuccess {
		log.Println("  restoreOnFail(): Request to restore, but the the build and test both succeeded")
		return p
	}
	// Changed files:
	for _, f := range p.changedFiles {
		log.Printf("restoreOnFail() restoring: %s", f)
		if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "git", "restore", "--", f); err != nil {
			log.Printf("  restoreOnFail() error: %v", err)
		}
	}
	// Added files:
	lines, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "git", "ls-files", "--others", "--exclude-standard")
	if err != nil {
		log.Printf("  restoreOnFail() error: %v", err)
	}
	for _, f := range lines {
		f := strings.TrimPrefix(f, "> ") // If added by runner.
		log.Printf("restoreOnFail() removing added file: %q", f)
		if strings.Contains(f, "*") {
			log.Printf("  restoreOnFail() error: filename contains wildcard: %q", f)
			return nil
		}
		_, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "rm", f)
		if err != nil {
			log.Printf("  restoreOnFail() error: %v", err)
		}
	}
	return p
}

// commitOrRestore Git commits the changes if the build was successful, else
// does a Git restore to undo changes.
func (p *Proc) commitOrRestore(commitMsg string, amend bool) *Proc {
	if p == nil {
		log.Println("  commitOrRestore() error: nil receiver")
		return nil
	}
	if !p.buildSuccess || !p.testSuccess {
		return p.restoreOnFail()
	}
	return p.commit(commitMsg, amend)
}

// commit does a Git commit, first adding an new files. If amend is
// true, then the prior commit message is used, else a new one.
func (p *Proc) commit(commitMsg string, amend bool) *Proc {
	if p == nil {
		log.Println("  commit() error: nil receiver")
		return nil
	}
	if !p.buildSuccess {
		log.Println("  commit(): Request to commit, but the build failed")
		return p
	}
	if !p.testSuccess {
		log.Println("  commit(): Request to commit, but the test failed")
		return p
	}
	// Add any new files.
	if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "git", "add", "--", "."); err != nil {
		log.Printf("  commit() error: %v", err)
	}
	if amend {
		if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "git", "commit", "-a", "--amend", "--no-edit"); err != nil {
			log.Printf("  commit() error: %v", err)
		}
	} else {
		if _, err := runLoggedCommand(context.Background(), p.fuchsiaDir, "git", "commit", "-a", "-m", commitMsg); err != nil {
			log.Printf("  commit() error: %v", err)
		}
	}
	return p
}

// buildSucceeded returns true if there has been a successful build.
func (p *Proc) buildSucceeded() (bool, error) {
	if p == nil {
		return false, errors.New("  buildSucceeded() error: nil receiver")
	}
	return p.buildSuccess, nil
}

// test runs the test with the name stored under the given key.
func (p *Proc) test(key string, chatty bool) *Proc {
	if p == nil {
		log.Println("  test() error: nil receiver")
		return nil
	}
	p.testSuccess = false
	test, ok := p.store[key].(string)
	if !ok {
		log.Printf("  test() error: test named %q not present in store", key)
		return nil
	}
	if err := newFxTest(p.fuchsiaDir).runTest(test, chatty); err != nil {
		log.Printf("  test(): error running test %q: %v", test, err)
		return p
	}
	log.Println("***************************************************************")
	log.Println(" test() success")
	log.Println("***************************************************************")
	p.testSuccess = true
	return p
}

// testSucceeded returns true if there has been a successful test.
func (p *Proc) testSucceeded() (bool, error) {
	if p == nil {
		return false, errors.New("  testSucceeded() error: nil receiver")
	}
	return p.testSuccess, nil
}

// success returns true if there has been a successful build and test.
func (p *Proc) success() (bool, error) {
	if p == nil {
		return false, errors.New("  success() error: nil receiver")
	}
	return p.buildSuccess && p.testSuccess, nil
}

// assertNoBootTest ensures that the test name stored under the given key is
// present in the build output. It is not an error if the key is present but
// the corresponding value is blank. In this case, no check is performed.
func (p *Proc) assertNoBootTest(key string) *Proc {
	if p == nil {
		log.Println("  assertNoBootTest() error: nil receiver")
		return nil
	}
	test, ok := p.store[key].(string)
	if !ok {
		log.Printf("  assertNoBootTest() error: no key %q in store", key)
		return nil
	}
	if test == "" {
		log.Printf("  assertNoBootTest(): test stored under %q is blank", key)
		return p // Not an error.
	}
	fxTestCmd := fmt.Sprintf("cd %s && fx test ?", p.fuchsiaDir)
	out, err := exec.Command("bash", "-c", fxTestCmd).Output()
	if err != nil {
		log.Printf("  assertNoBootTest() error out: %v\nerror: %v", string(out), err)
		return nil
	}
	fullTestPath := fmt.Sprintf("/boot/test/%s", test)
	if strings.Index(string(out), fullTestPath) != -1 {
		log.Printf("  assertNoBootTest() error: found %q", fullTestPath)
		return nil
	}
	log.Printf("Confirmed %q not present in bringup", fullTestPath)
	return p
}
