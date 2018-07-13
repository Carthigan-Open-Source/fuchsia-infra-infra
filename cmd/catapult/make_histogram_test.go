package main_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	main "fuchsia.googlesource.com/infra/infra/cmd/catapult"
	schema "fuchsia.googlesource.com/infra/infra/perf/schema/v1"
	"github.com/google/subcommands"
	"github.com/kr/pretty"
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

// runCommand runs MakeHistogramCommand with the given arguments and returns
// the CmdTestResult describing the outcome.
func runCommand(cmd main.MakeHistogramCommand, argv []string) CmdTestResult {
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

// TestMakeHistogram tests the make_histogram subcommand.
//
// Error messages throughout this test are intentionally vague and that is ok,
// since the subcommand itself should be logging descriptive failure messages
// when things go wrong.
func TestMakeHistogramExecution(t *testing.T) {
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

	t.Run("fails when diagnostics contain '/'", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			// Diagnostic flags with slashes
			"-test-suite", "test/test/suite",
			"-bots", "test/bucket",
			"-masters", "test/builder",
			"-execution-timestamp-ms", "123456789",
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
			"-bots", "test_bucket",
			"-masters", "test_builder",
			"-execution-timestamp-ms", "123456789",
			"filename_not_important",
		}) == CmdArgsErr {
			t.Fatal("should have successfully parsed flags")
		}
	})

	t.Run("fails when -bucket flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "",
			"-masters", "test_builder",
			"-execution-timestamp-ms", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when -builder flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "test_bucket",
			"-masters", "",
			"-execution-timestamp-ms", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when -test-suite flag is empty", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "",
			"-bots", "test_bucket",
			"-masters", "test_builder",
			"-execution-timestamp-ms", "123456789",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when -execution-timestamp-ms flag is not a valid uint", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "test_bucket",
			"-masters", "test_builder",
			"-execution-timestamp-ms", "not_a_number",
			"filename_not_important",
		}) != CmdArgsErr {
			t.Fatal("should have failed to parse_flags")
		}
	})

	t.Run("fails when -execution-timestamp-ms flag is unspecified", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "test_bucket",
			"-masters", "test_builder",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})

	t.Run("fails when given only one of -revision-diagnostic or -revision", func(t *testing.T) {
		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "test_bucket",
			"-masters", "test_builder",
			"-execution-timestamp-ms", "123456789",
			"-revision-diagnostic", "fuchsiaGarnetRevisions",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}

		if runCommand(main.MakeHistogramCommand{ReadFile: testReadFile}, []string{
			"-test-suite", "test_suite",
			"-bots", "test_builder",
			"-masters", "test_bucket",
			"-execution-timestamp-ms", "123456789",
			"-revision", "deadbeef",
			"filename_not_important",
		}) != CmdExecErr {
			t.Fatal("should have failed to execute")
		}
	})
}

func TestMakeHistogramOutput(t *testing.T) {
	t.Run("produces a HistogramSet", func(t *testing.T) {
		input, err := json.Marshal([]schema.BenchmarkData{{
			Label: "foo_test_suite",
			Unit:  "ns",
			Samples: []schema.Sample{
				{Label: "foo_test_a", Values: []float64{1, 2, 3}},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}

		var expected []map[string]interface{}
		if err := json.Unmarshal([]byte(`[
			{
				"guid":   "dummy_guid_1",
				"type":   "GenericSet",
				"values": [123456789]
			},
			{
				"guid":   "dummy_guid_2",
				"type":   "GenericSet",
				"values": ["test_suite"]
			},

			{
				"guid":   "dummy_guid_3",
				"type":   "GenericSet",
				"values": ["test_builder"]
			},
			{
				"guid":   "dummy_guid_4",
				"type":   "GenericSet",
				"values": ["test_bucket"]
			},
			{
				"guid":   "dummy_guid_5",
				"type":   "GenericSet",
				"values": ["deadbeef"]
			},
			{
				"guid":   "dummy_guid_6",
				"type":   "GenericSet",
				"values": [["Build Log", "test_log_url"]]
			},
			{
				"description": "",
				"diagnostics": {
					"benchmarks": "dummy_guid_2",
					"bots":       "dummy_guid_3",
					"chromiumCommitPositions": "dummy_guid_1",
					"fuchsiaGarnetRevisions":  "dummy_guid_5",
					"logUrls":                 "dummy_guid_6",
					"masters":                 "dummy_guid_4"
				},
				"guid":               "dummy_guid_0",
				"maxNumSampleValues": 3,
				"name":               "foo_test_suite_foo_test_a",
				"numNans":            0,
				"running": [
					3,
					0.000003,
					-13.218257401554922,
					0.000002,
					0.000001,
					0.000006,
					1.0000000000000002e-12
				],
				"unit": "ms_smallerIsBetter"
			}]`), &expected); err != nil {
			t.Fatal(err)
		}

		// The output of the command.
		var actual []map[string]interface{}
		cmd := main.MakeHistogramCommand{
			UseDummyGuids: true,
			ReadFile: func(_ string) ([]byte, error) {
				return input, nil
			},
			WriteFile: func(_ string, content []byte, _ os.FileMode) error {
				// Save file contents.
				return json.Unmarshal(content, &actual)
			},
		}

		result := runCommand(cmd, []string{
			// Diagnostic flags
			"-test-suite", "test_suite",
			"-bots", "test_builder",
			"-masters", "test_bucket",
			"-execution-timestamp-ms", "123456789",
			"-revision-diagnostic", "fuchsiaGarnetRevisions",
			"-revision", "deadbeef",
			"-log-url", "test_log_url",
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

		if !reflect.DeepEqual(expected, actual) {
			// Print the diff ourselves, since pretty.Pdiff and pretty.Ldiff
			// don't format nicely.
			failure := "expect HistogramSet differs from output at:\n"
			for i, diff := range pretty.Diff(expected, actual) {
				failure += fmt.Sprintf("%d: %v\n", i, diff)
			}
			t.Errorf(failure)
		}
	})
}
