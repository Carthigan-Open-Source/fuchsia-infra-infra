// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Codifier
//
// This main is a demo of the Codifier operators applied to a real bulk
// modification task. The task is to convert bootfs_tests to
// fuchsia_unittest_package tests and add the new tests to the core product.
//
// The bulk update steps:
//   - Find a list of targets in //bundles/bringup/BUILD.gn.
//   - For each target, find its BUILD file and
//     - Remove the target bootfs_test() test.
//     - Add a fuchsia_unittest_package() with the correct information.
//     - Add the new package test to a `group("tests")` clause, or
//       add a new one if needed.
//   - Traverse up the BUILD file's path, adding the correct child to each new
//     BUILD file's `group("tests")` clause so that the new test is included in
//     core tests.
//
// For this task, we need a core product with both bringup and core tests. So
// configure like:
//   $ fx set core.qemu-x64 --with-base bundles/buildbot:bringup --with bundles:tests
//
// Run like:
//   $ go run . --stop_after=15     # stop after 15 successful target updates.
//   $ go run . --amend             # use if restarting to continue a CL.
//
// The demo will check the changes for each successful target into git. The end
// result is a CL ready to submit for review. As it runs, it also writes the
// results of all modified targets to skiplist.txt, which means that each
// subsequent run of Codifier picks up where the last one left off. In this
// case, run with the --amend flag so that the same commit is updated.
//
// To reset between runs of Codifier, use git commands to reset/restore the
// repo. Also, manually delete lines added to the skiplist. Tip: use `git diff`
// to see the exact modifications made by Codifier.

package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"strings"

	"go.fuchsia.dev/infra/codifier"
)

const (
	fuchsiaHome = "~/fuchsia"

	// The new package template to fill out and add to BUILD files.
	fuchsiaUnittestPackageTemplate = `

fuchsia_unittest_package("%s") {
	package_name = "%s"
  deps = [ ":%s" ]
}

`
	// The commit message used as successful changes are committed to git.
	commitMsg = `
[core] Move bootfs_test() to core.

Updates many boot tests by moving them from bootfs_test() to core tests.
Specifically, for each bootfs_test target in //bundles/bringup:tests,
• The bootfs_test() is deleted from bringup
• A fuchsia_unittest_package is added
• A group("tests") clause is update or added to refer to the packaged
  test
• For each parent build file of the target, group("tests") clauses are
  added or modified to ensure that the new test package will be included
  in the core tests

Some bootfs_tests were not deleted, per request of engineers. These are
the tests marked "both" in go/bringup-test-survey. As a result, these
tests are now in both bootfs and core.

Context: go/bringup-test-modernization

Tested:
• Confirmed that the bootfs_tests tests are no longer present in bringup
• Confirmed packaged tests are present in 'fx list-packages'
• Confirmed that the packaged tests run successfully in core

All changes, builds, tests, and the creation of this CL were performed
automatically by Codifier (go/codifier).

Bug: 60096
`

	// These are the import lines to add or delete. The linefeeds are not included.
	fuchsiaUnittestPackageImport = `import("//src/sys/build/fuchsia_unittest_package.gni")`
	bootfsTestImport             = `import("//build/testing/bootfs_test.gni")`

	// The keys used to store the names of the old and news tests.
	newPackageKey = "newPackageKey"
	oldTestKey    = "oldTestKey"

	// The main file used as the source of build targets to convert.
	bringupFilename = "//bundles/bringup/BUILD.gn"

	// A list of build targets to skip, either because they're done already in
	// this or another pending CL, or because they don't convert correctly.
	skiplistfilename = "skiplist.txt"

	// Control:
	// TODO(gboone@): Make these command line flags? They were used only rarely,
	// primarily for debugging.
	// Stop after a given number of attempts, if non-zero.
	stopAfterAttempts = 0
	// Stop if there is an error instead of marking it as "build failed" and continuing.
	stopOnBuildError = true
	// Stop if there is an error instead of marking it as "build failed" and continuing.
	stopOnTestError = false
	// Stop after doing just one build target, before committing the changes.
	stopBeforeCommitOrRestore = false
	// Stop after doing just one build target, after committing/restoring the changes.
	stopAfterCommitOrRestore = false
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
	if f.amend == true {
		log.Println(" [amend = true] Will amend changes to previous commit")
	} else {
		log.Println(" [amend = false] Will create new commit message")
	}
	return f
}

// Step 1: Find the target bootfs_test target and its dependencies. To do that,
// read the file, find the clause with the target name, and read the deps. While
// a build file could have many bootfs_test()'s, there is only one with the
// given target name. Return a Proc with the deps extracted and stored, the
// name of the test used in the bootfs_test(), and an error condition.
func bootfsTargetAndDeps(buildFile, bootfsTestName string, targetBuildFileProc *codifier.Proc) (*codifier.Proc, string, error) {
	log.Printf("=== 1 ==> Looking for bootfs_test target %s...", bootfsTestName)
	bootfsScope := targetBuildFileProc.ScopeNamed(bootfsTestName).ExtractList("deps")

	if bootfsScope == nil {
		return nil, "", errors.New("  bootfsTargetAndDeps(): couldn't find bootfs scope")
	}

	bootFsTestDeps := bootfsScope.ListValue("deps")
	// There should be only one dependency in the bootfs_test, the test.
	if len(bootFsTestDeps) != 1 {
		return nil, "", fmt.Errorf("  bootfsTargetAndDeps(): expected only 1 dep for bootfs_test, but found: %v", bootFsTestDeps)
	}
	// The test() name is the dependency in bootfs_test().
	testName := bootFsTestDeps[0]

	// Assumes dependency defined in same file. TODO(gboone@): Generalize.
	if testName[0] != ':' {
		return nil, "", fmt.Errorf("  bootfsTargetAndDeps(): non-local dependency: %s", testName)
	}
	testName = testName[1:] // drop the leading ':'.

	return bootfsScope, testName, nil
}

// Step 2 and some of the others are in-lined in convertBootfsTests().

// Step 3: Check if this file already has a fuchsia_unittest_package for this
// test. We don't know the package name, so we look at all of the
// fuchsia_unittest_package clauses for one that depends on the known test.
func checkForExistingPackage(fileContents, testName string) string {
	log.Println("=== 3 ==> Checking for target fuchsia_unittest_package...")
	// Note that, actually, we look for "unittest_package" which will cover both
	// the fuchsia_unittest_package and the older unittest_package.
	var packageName string
	codifier.NewProcFromString(fileContents).ForEachScopeOfType("unittest_package",
		func(i int, c *codifier.Proc) *codifier.Proc {
			c = c.ExtractList("deps")
			if c != nil && c.ListContains("deps", testName) {
				name := c.Store["unittest_package"]
				if packageName != "" && name != nil {
					packageName = name.(string)
				}
			}
			return c
		})
	return packageName
}

// Step 4: Look in the test() in the same file for the output_name. If the test
// clause has an output_name, use that. Else it's the test name.
func disambiguateOutputName(testName, fileContents string) string {
	log.Printf(`=== 4 ==> Looking for test("%s") {...}`, testName)
	t := codifier.NewProcFromString(fileContents).ScopeNamed(testName).
		ExtractValue("output_name")

	outputName := t.Value("output_name")
	if outputName == "" {
		outputName = testName
	}
	log.Printf("test name = %s, output_name = %s", testName, outputName)
	return outputName
}

// Step 5: Create the fuchsia_unittest_package clause.
func newUnittestPackage(testName, outputName, fileContents string) (string, string) {
	// First, create a name for the new fuchsia_unittest_package.
	newFUTPkgName := fmt.Sprintf("%s-test-pkg", testName)
	newFUTPkgName = strings.ReplaceAll(newFUTPkgName, "test-test-", "test-")
	newFUTPkgName = strings.ReplaceAll(newFUTPkgName, "--", "-")
	// Package names can't have underscores.
	newFUTPkgName = strings.ReplaceAll(newFUTPkgName, "_", "-")
	log.Printf(`=== 5 ==> Creating fuchsia_unittest_package("%s") {...}`, newFUTPkgName)
	// The template needs: package name, output package name, test output name, test name
	newClause := fmt.Sprintf(fuchsiaUnittestPackageTemplate, newFUTPkgName, outputName, testName)

	return newFUTPkgName, newClause
}

// Given the //bundles/bringup:tests scope and a target bootfs_test from within
// its deps, attempt to rewrite the target from a bootfs_test to a
// fuchsia_unittest_package. If successful, remove the target from the given
// scope and returning it.
//
// convertBootfsTests is called by DoFnWith, so it should return the replacement
// of the input scope string, or return it unchanged if the target isn't updated
// successfully.
//
// Return the updated string, a list of any files that were changed, and a map
// of new key/value pairs that should be added to the caller's store.
func convertBootfsTests(targetPath, scope string) (string, []string, map[string]interface{}, error) {
	log.Printf("=== === ==> Converting %s...  <== === ===", targetPath)
	storeAdditions := make(map[string]interface{})

	// Step 0: Find the BUILD.gn file and the target within it.
	buildFile, bootfsTestName, err := codifier.SplitGNBuildTarget(fuchsiaHome, targetPath)
	if err != nil {
		return "", nil, nil, err
	}
	targetBuildFileProc := codifier.NewProcFromFile(buildFile)
	if targetBuildFileProc == nil {
		return "", nil, nil, fmt.Errorf("  convertBootfsTests() error: couldn't read build file %q: %v", buildFile, err)
	}

	// Because we'll focus on multiple scopes, we'll want to start from the whole
	// scope multiple times. But we won't want to reread the file each time.
	// Remember, after a ScopeNamed() is applied, a Proc contains _only_ the
	// extraced scope. To use the whole file scope again without rereading it, we
	// can extract it with OriginalContents(), then later create new Procs from it
	// using NewProcFromString(). So create proc to reuse and a copy of its
	// contents.
	fileContents := targetBuildFileProc.OriginalContents()

	// We can't check for an existing fuchsia_unittest_package named like the
	// target because we don't know if it actually corresponds to the named
	// bootfs_test that brought us here. We have to look at the given bootfs_test,
	// read which test it points to, then see if there's a
	// fuchsia_unittest_package for that test.

	// Step 1. Extract the target test dependencies and the test name in the
	// bootfs_test target.
	bootfsScope, testName, err := bootfsTargetAndDeps(buildFile, bootfsTestName, targetBuildFileProc)
	if err != nil {
		return "", nil, nil, err
	}

	// Step 2: Remove the existing bootfs_test. StopIfInList() sets
	// targetBuildFileProc to nil if targetBuildFileProc.Store["bothList"]
	// contains targetpath.
	log.Printf(`=== 2 ==> Deleting bootfs_test("%s") {...}`, testName)
	targetBuildFileProc = bootfsScope.ReadFileIntoList("bothlist.txt", "bothlist").
		StopIfInList(targetPath, "bothlist").Delete().ClearStore().ApplyChanges()

	if targetBuildFileProc == nil {
		return "", nil, nil, errors.New("  updateDeps() error: failed to delete bootfs_test")
	}

	// Step 3. The testName may already be wrapped in a fuchsia_unittest*.
	packageName := checkForExistingPackage(fileContents, testName)

	var outputName string
	if packageName != "" {
		log.Println("found an existing fuchsia_unittest_package; won't modify")
	} else {
		log.Println("did not find an existing fuchsia_unittest_package; will add")

		outputName = disambiguateOutputName(testName, fileContents) // Step 4.
		var newClause string
		packageName, newClause = newUnittestPackage(testName, outputName, fileContents) // Step 5.
		targetBuildFileProc = targetBuildFileProc.Append(newClause)
		if targetBuildFileProc == nil {
			return "", nil, nil, errors.New("  updateDeps() error: problem adding fuchsia_unittest_package")
		}
	}

	// We'll need the new package name for testing later.
	storeAdditions[newPackageKey] = packageName
	storeAdditions[oldTestKey] = outputName // Blank if a package already exists.

	// Step 6: Update the imports.
	log.Println(`=== 6 ==> Updating imports`)
	targetBuildFileProc = targetBuildFileProc.RemoveIfNotNeeded("bootfs_test\\(", bootfsTestImport)
	// This addition is put at the end of the imports, which means they may be out
	// of alphabetical order. The `gn format` command will fix that later.
	// To match imports that occur at the start of the line, use "(?m)^import".
	targetBuildFileProc = targetBuildFileProc.AddIfNeeded("fuchsia_unittest_package", "(?m)^import\\(", fuchsiaUnittestPackageImport)

	// Step 7: Add test package to core test.
	// To add to the core tests, update the test group and check the parents test
	// groups.
	log.Println(`=== 7 ==> Adding test to core tests`)
	targetBuildFileProc = targetBuildFileProc.AddTestsGroup(":" + packageName).AddParentTests(buildFile)

	// Step 8: Write the changes.
	log.Println(`=== 8 ==> Writing files`)
	targetBuildFileProc = targetBuildFileProc.WriteFile()
	if targetBuildFileProc == nil {
		return scope, nil, nil, errors.New("  updateDeps() error: nil proc")
	}

	// Step 9: Finally, delete the buildfile/target line in the original file.
	log.Println(`=== 9 ==> Updating bringup bundle build file`)
	scope = codifier.RemoveLineWith(scope, targetPath)
	changedFiles, _ := targetBuildFileProc.ChangedFilesList()
	changedFiles.Add(buildFile)

	// Done. Return the changed scope, the changed files, and the changed store
	// to the calling Proc.
	return scope, changedFiles, storeAdditions, nil
}

// listLog logs the given message, then each item in the list, with numbering.
func listLog(msg string, items []string) {
	log.Printf("%s", msg)
	for i, item := range items {
		log.Printf("  %d: %q", i, item)
	}
}

func main() {
	log.Print("=== === === Codifier started === === ===")

	flags := setupFlags()
	amend := flags.amend // Will always amend after the first commit.

	var successes, attempts int
	for i := 0; ; i++ {

		// Read the bringup file, look in its tests clause, and find a target in the
		// deps that isn't in the skiplist. Store the target under "target".
		p := codifier.NewProcFromFile(bringupFilename).ScopeNamed("tests").ExtractList("deps").
			PickUnskiplisted("deps", skiplistfilename, "target")

		if p == nil { // Ie, error or all files are skipped.
			break
		}

		// Apply our update function to the target, apply the changes made to the
		// "tests" scope in the bringup file, then write it, format it, and build.
		// Note that the storage key "target" persists across ApplyChanges().
		p = p.DoFnWith("target", convertBootfsTests).ApplyChanges().
			WriteFile().GNFormat().Build()

		if changedFiles, err := p.ChangedFilesList(); err == nil {
			listLog("=== Codifier changed the following files:", changedFiles)
			log.Printf("%s\n%#v", "=== Codifier changed the following files:", changedFiles)
		}

		built, err := p.BuildSucceeded()
		if stopOnBuildError && (err != nil || !built) { // Stop on error.
			log.Println(" === === Stopping on build failure === ===")
			return
		}
		if built {
			// Check that the test was actually removed, then run the test in the
			// successful build.
			p = p.AssertNoBootTest(oldTestKey).Test(newPackageKey, false)
			if tested, err := p.TestSucceeded(); stopOnTestError && (err != nil || !tested) { // Stop on error.
				log.Println(" === === Stopping on test failure === ===")
				return
			}
		}

		if stopAfterAttempts != 0 && i+1 == stopAfterAttempts {
			log.Printf(" === === Stopping after %d attempts === ===", stopAfterAttempts)
			return
		}

		if stopBeforeCommitOrRestore {
			log.Println(" === === Stopping before commit or restore === ===")
			return
		}

		// Update git and write the target to the skiplist file.
		p = p.CommitOrRestore(commitMsg, amend).AddToSkiplist("target", skiplistfilename)

		if Success, err := p.Success(); Success && err == nil {
			successes++
			amend = true // Always amend after the first one.
		}
		attempts++
		prc := 100.0 * float32(successes) / float32(attempts) // attempts just incremented, so not == 0.
		log.Printf("=== === === %d successes of %d attempts (%.2f%%) === === ===", successes, attempts, prc)

		if flags.stopAfter != 0 && successes == flags.stopAfter {
			log.Printf(" === === Stopping after %d successes === ===", successes)
			return
		}

		if stopAfterCommitOrRestore {
			log.Println(" === === Stopping after commit or restore === ===")
			return
		}
	}
	log.Print("=== === === Codifier completed === === ===")
}
