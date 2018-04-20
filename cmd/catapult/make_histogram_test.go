package main_test

import (
	"context"
	"flag"
	"os"
	"strings"
	"testing"

	main "fuchsia.googlesource.com/infra/infra/cmd/catapult"
	"github.com/google/subcommands"
)

// CmdTestResult describes the result of invoking a command line app.
type CmdTestResult int

// The possible CmdTestResult values.
const (
	// CmdArgsErr signifies a failure to parse command-line arguments.
	CmdArgsErr CmdTestResult = iota
	// CmdExecErr signifies an execution error.
	CmdExecErr
	// CmdSuccess signifies a successful run.
	CmdSuccess
)

// TestMakeHistogram tests the make_histogram subcommand.
//
// Error messages throughout this test are intentionally vague and that is ok,
// since the subcommand itself should be logging descriptive failure messages
// when things go wrong.
func TestMakeHistogram(t *testing.T) {
	// Testing MakeHistogramCommand.ReadFile callback.
	//
	// Returns JSON benchmark output.
	testReadFile := func(_ string) ([]byte, error) {
		return []byte(strings.Trim(`
		[{
			"label": "test_output",
			"unit": "ns",
			"samples": [{
				"label": "test_sample",
				"values": [1, 2, 3]
			}]
		}]
		`, " ")), nil
	}

	// runCommand runs MakeHistogramCommand with the given arguments and returns
	// the CmdTestResult describing the outcome.
	runCommand := func(cmd main.MakeHistogramCommand, argv []string) CmdTestResult {
		// Parse the given flags.
		flagSet := flag.NewFlagSet("", flag.ContinueOnError)
		cmd.SetFlags(flagSet)
		if err := flagSet.Parse(argv); err != nil {
			// Flag parsing failed.
			return CmdArgsErr
		}

		// Invoke the command with the parsed flags.
		if cmd.Execute(context.Background(), flagSet) != subcommands.ExitSuccess {
			return CmdExecErr
		}
		return CmdSuccess
	}

	t.Run("fails when diagnostics contain '/'", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			// Diagnostic flags with slashes
			"-test-suite", "test/test/suite",
			"-bucket", "test/bucket",
			"-builder", "test/builder",
			"-datetime", "123456789",
			// input file
			"filename_not_important",
		}) != CmdArgsErr {
			t.Error("should have failed to parse flags")
		}
	})

	t.Run("works when diagnostics do not contain '/'", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			// Diagnostic flags, no slashes.
			"-test-suite", "test_suite",
			"-bucket", "test_bucket",
			"-builder", "test_builder",
			"-datetime", "123456789",
			"filename_not_important",
		}) == CmdArgsErr {
			t.Fatal("should have successfully parsed flags")
		}
	})

	t.Run("fails when -bucket flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bucket", "",
			"-builder", "test_builder",
			"-datetime", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when -builder flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bucket", "test_bucket",
			"-builder", "",
			"-datetime", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when -test-suite flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "",
			"-bucket", "test_bucket",
			"-builder", "test_builder",
			"-datetime", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	// TODO(kjharland): Replace with execution-timestamp-ms
	t.Run("fails when -datetime flag is not a valid uint", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bucket", "test_bucket",
			"-builder", "test_builder",
			"-datetime", "not_a_number",
			"filename_not_important",
		}) != CmdArgsErr {
			t.Fatal("should have failed to parse_flags")
		}
	})

	// TODO(kjharland): Replace with execution-timestamp-ms
	t.Run("fails when -datetime flag is unspecified", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bucket", "test_bucket",
			"-builder", "test_builder",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	// This is really just a smoke test since we can't parse the output
	// HistogramSet or expect values for things like GUIDs.
	t.Run("produces a HistogramSet", func(t *testing.T) {
		// The output of the command.
		var output string
		cmd := main.MakeHistogramCommand{
			ReadFile: testReadFile,
			WriteFile: func(_ string, content []byte, _ os.FileMode) error {
				// Save file contents.
				output = string(content)
				return nil
			},
		}

		result := runCommand(cmd, []string{
			// Diagnostic flags
			"-test-suite", "test_suite",
			"-bucket", "test_bucket",
			"-builder", "test_builder",
			"-datetime", "123456789",
			// Specify -output so cmd.WriteFile is called.
			"-output", "output_filename_not_important",
			// input file
			"filename_not_important",
		})

		switch result {
		case CmdArgsErr:
			t.Fatal("failed to parse arguments")
			break
		case CmdExecErr:
			t.Fatal("failed to execute command")
			break
		}

		if output == "" {
			t.Errorf("command produced empty output")
		}
	})
}
