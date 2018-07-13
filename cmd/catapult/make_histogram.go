// Copyright 2017 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"fuchsia.googlesource.com/infra/infra/catapult"
	schema "fuchsia.googlesource.com/infra/infra/perf/schema/v1"
	"github.com/google/subcommands"
	uuid "github.com/satori/go.uuid"
	"go.chromium.org/luci/common/clock/clockflag"
	"go.chromium.org/luci/logdog/api/logpb"
	"go.chromium.org/luci/logdog/client/butlerlib/bootstrap"
	"go.chromium.org/luci/logdog/client/butlerlib/streamproto"
)

// sharedDiagnostics contains the values to use in the HistogramSet generated
// by this subcommand.
//
// Catapult requires a specific set of shared diagnostics to be present on a
// HistogramSet before uploading to the dashboard. Those required diagnostics
// are:
//
// * bots - a GenericSet of strings containing bot hostnames
// * benchmarks - a GenericSet of strings containing Telemetry
//     benchmark names.
// * chromiumCommitPositions - a GenericSet of numbers containing
//     Chromium commit positions.
// * masters - a GenericSet of strings containing buildbot master hostnames.
//
// There are other, optional diagnostics. Those may be added to this struct as
// needed.
//
// Because the names of some diagnostics are not relevant to users of this tool
// it is ok for this subcommand and this struct to use different names for any
// of them so long as the names are mapped back to their counterparts when the
// HistogramSet is constructed.
//
// Forward slashes are not allowed in diagnostic values.  They would break the
// way Catapult indexes data.
//
// To learn more about Catapult Diagnostics, see:
// https://github.com/catapult-project/catapult/blob/master/docs/how-to-write-metrics.md
type sharedDiagnostics struct {
	// Required diagnostics.

	// The value displayed in the "test-suite" field in the Catapult dashboard.
	//
	// This is written to the "test-suite" diagnostic in the resulting
	// HistogramSet. This should be set to the name of the test suite we're
	// creating a HistogramSet for. e.g. "my_tests".
	testSuite diagnosticFlag

	// The value displayed in the "bots" field in the Catapult dashboard.
	//
	// This is written to the "bots" diagnostic in the resulting HistogramSet.
	// Since "bot" is an outdated term from the days when BuildBot was still in
	// use, convention is to use the name of the builder that ran the tests.
	bots diagnosticFlag

	// The value dispalyed in the "masters" field in the Catpult dashboard.
	//
	// This is written to the "masters" diagnostic in the resulting HistogramSet.
	// Since "master" is an outdated term from the days when BuildBot was still
	// in use, convention is to use the name of the bucket containing the builder
	// that ran the tests.
	masters diagnosticFlag

	// The time when tests were executed, expressed in ms since the UNIX Epoch.
	//
	// This is written to the "chromiumCommitPositions" diagnostic in the
	// resulting histogram set. The Catapult dashboard uses this value to order
	// sample points in a graph.
	executionTimestampMs uint64

	// Fuchsia-specific diagnostic flags.

	// The name of the Catapult diagnostic which contains the project revision.
	//
	// This information is used to display the project and revision of the given
	// data in the perf dashboard, and shows up under the sample point's tooltip.
	// If this is provided, revision must also be provided.
	revisionDiagnostic string

	// The revision corresponding to the given data.
	//
	// If this is provided, revisionDiagnostic must also be provided.
	revision string

	// A link to the LUCI build log page.
	//
	// This is rendered as a link on the corresponding sample points in the
	// performance dashboard.
	logURL string
}

// diagnosticFlag is a flags.Value for a shared diagnostic. (See sharedDiagnotics docs).
type diagnosticFlag string

// String implements flags.Value
func (df *diagnosticFlag) String() string {
	return string(*df)
}

// Set implements flags.Value
func (df *diagnosticFlag) Set(value string) error {
	if strings.Contains(value, "/") {
		return fmt.Errorf("cannot have forward slash, got %s", value)
	}
	*df = diagnosticFlag(value)
	return nil
}

type MakeHistogramCommand struct {
	// ReadFile is the callback that this command uses to read the input file.
	ReadFile func(filepath string) ([]byte, error)

	// WriteFile is the callback that this command uses to write the output file.
	WriteFile func(filepath string, content []byte, mode os.FileMode) error

	sharedDiagnostics sharedDiagnostics

	// The filepath to write output to.  If unspecified, stdout is used.
	output string

	// Optional name of the LogDog stream to write the input file to.
	logName string
}

func (*MakeHistogramCommand) Name() string {
	return "make_histogram"
}

func (*MakeHistogramCommand) Usage() string {
	return "make_histogram [options] input_file"
}

func (*MakeHistogramCommand) Synopsis() string {
	return "Converts performance test output to a catapult HistogramSet"
}

func (cmd *MakeHistogramCommand) SetFlags(flags *flag.FlagSet) {
	flags.Var(
		&cmd.sharedDiagnostics.testSuite,
		"test-suite",
		"The 'test-suite' value to use in the dashboard")
	flags.Var(
		&cmd.sharedDiagnostics.bots, "bots",
		"The 'bots' value to use in the dashboard. Often corresponds to a builder name")
	flags.Var(
		&cmd.sharedDiagnostics.masters, "masters",
		"The 'masters' value to use in the dashboard. Often corresponds to a bucket name")
	flags.Uint64Var(
		&cmd.sharedDiagnostics.executionTimestampMs, "execution-timestamp-ms", 0,
		"The time at which the tests were executed, expressed as ms since the UNIX epoch")

	flags.StringVar(&cmd.output, "output", "",
		"filepath to write output to. If unspecified, stdout is used.")
	flags.StringVar(&cmd.logName, "logdog-stream-name", "",
		"Name of the LogDog stream to write file contents to. If empty, no log is written")

	// TODO(kharland): Add a snippet which points to all of the registered Fuchsia diagnostic
	// names that can be used here.
	flags.StringVar(&cmd.sharedDiagnostics.revisionDiagnostic,
		"revision-diagnostic", "",
		"Name of diagnostic which holds the revision number corresponding to the given "+
			"data.  If set, -revision must also be set.  This name must be registered "+
			"with the Catapult dashboard or the upload will fail silently. See the "+
			"README.md for a list of acceptable values.")
	flags.StringVar(&cmd.sharedDiagnostics.revision,
		"revision", "",
		"The revision correpsonding to the given sample data.  If set, "+
			"-revision-diagnostic must also be set.")

	// TODO(kjharland): Make this required once builders have been updated.
	flags.StringVar(&cmd.sharedDiagnostics.logURL,
		"log-url", "", "URL to the LUCI build log page.")
}

// Execute converts performance test output to a catapult HistogramSet.
//
// A shared diagnostic will appear in the resulting HistogramSet for each
// diagnostic flag specified when invoking this subcommand.
//
// For more information about the HistogramSet format, See
// https://github.com/catapult-project/catapult/blob/master/docs/histogram-set-json-format.md
func (cmd *MakeHistogramCommand) Execute(ctx context.Context, f *flag.FlagSet, _ ...interface{}) subcommands.ExitStatus {
	// A mapping of diagnostic names to values.  The key-value pairs of this map
	// are converted into Diagnostics and attached to the resulting HistogramSet
	diagnosticNameToValue := make(map[string]interface{})

	if f.NArg() != 1 {
		log.Println("missing input_file")
		return subcommands.ExitFailure
	}

	// Verify that all diagnostics were specified. We can't do this in
	// diagnosticFlag.Set because it is not called unless the flag is specified
	// on the command line.
	if cmd.sharedDiagnostics.masters == "" {
		log.Println("-masters is required")
		return subcommands.ExitFailure
	}
	if cmd.sharedDiagnostics.bots == "" {
		log.Println("-bots is required")
		return subcommands.ExitFailure
	}
	if cmd.sharedDiagnostics.executionTimestampMs == 0 {
		log.Println("-execution-timestamp-ms is required")
		return subcommands.ExitFailure
	}
	if cmd.sharedDiagnostics.testSuite == "" {
		log.Println("-test-suite is required")
		return subcommands.ExitFailure
	}
	// TODO(kjharland): Make this required once builders have been updated.
	if cmd.sharedDiagnostics.logURL != "" {
		diagnosticNameToValue["log_url"] = cmd.sharedDiagnostics.logURL
	}

	// Record all required diagnostic values.
	diagnosticNameToValue["chromiumCommitPositions"] = cmd.sharedDiagnostics.executionTimestampMs
	diagnosticNameToValue["benchmarks"] = cmd.sharedDiagnostics.testSuite
	diagnosticNameToValue["bots"] = cmd.sharedDiagnostics.bots
	diagnosticNameToValue["masters"] = cmd.sharedDiagnostics.masters

	// Verify and record the optional revision diagnostic.
	revisionDiagnostic := cmd.sharedDiagnostics.revisionDiagnostic
	revision := cmd.sharedDiagnostics.revision
	if (revisionDiagnostic == "") != (revision == "") {
		log.Println("specify -revision-diagnostic and -revision together or not at all")
		return subcommands.ExitFailure
	} else if revisionDiagnostic != "" {
		diagnosticNameToValue[revisionDiagnostic] = revision
	}

	inputFile := f.Arg(0)
	blob, err := cmd.ReadFile(inputFile)
	if err != nil {
		log.Println(err)
		return subcommands.ExitFailure
	}

	if cmd.logName != "" {
		if _, err := writeToLogDog(cmd.logName, blob); err != nil {
			log.Printf("failed to log input: %v\n", err)
			return subcommands.ExitFailure
		}
	}

	histogramSet := new(catapult.HistogramSet)
	var benchmarkDatas []schema.BenchmarkData
	if err := json.Unmarshal(blob, &benchmarkDatas); err != nil {
		log.Println(err)
		return subcommands.ExitFailure
	}

	// Generate Histograms from test results.
	var histograms []catapult.Histogram
	for _, benchmarkData := range benchmarkDatas {
		newHistograms, err := catapult.ConvertBenchmarkDataToHistograms(benchmarkData)
		if err != nil {
			log.Println("failed to create histograms:", err)
			return subcommands.ExitFailure
		}
		histograms = append(histograms, newHistograms...)
	}

	// Track whether any single Histogram addition failed. We do this instead of
	// exiting after a single error to expose as many errors as possible.
	anyAddFailed := false
	for _, histogram := range histograms {
		if err := histogramSet.AddHistogram(histogram); err != nil {
			log.Println(err)
			anyAddFailed = true
		}
	}
	if anyAddFailed {
		return subcommands.ExitFailure
	}

	// Add all shared diagnostics to the HistogramSet.
	addSharedDiagnostics(histogramSet, diagnosticNameToValue)

	js, err := json.Marshal(histogramSet.ToJSON())
	if err != nil {
		log.Println(err)
		return subcommands.ExitFailure
	}

	// Log the serialized HistogramSet.
	if cmd.output == "" {
		fmt.Println(string(js))
	} else {
		// Write the file with permissions:
		// user: read, write
		// group: read, write
		// others: read
		if err := cmd.WriteFile(cmd.output, js, 0664); err != nil {
			log.Fatal("failed to write histogram set to file:", err)
		}
	}
	return subcommands.ExitSuccess
}

func addSharedDiagnostics(histogramSet *catapult.HistogramSet, diagnosticNameToValue map[string]interface{}) {
	// Helper to add a diagnostic with the given name and value.
	doAdd := func(diagName string, diagValue interface{}) {
		histogramSet.AddSharedDiagnostic(diagName, &catapult.GenericSetDiagnostic{
			Type:   catapult.DiagnosticTypeGenericSet,
			GUID:   uuid.NewV4().String(),
			Values: []interface{}{diagValue},
		})
	}

	// chromiumCommitPositions must come first or Catapult will reject the upload.
	// Explicity add it before continuing.
	ccpName := "chromiumCommitPositions"
	ccpValue, ok := diagnosticNameToValue[ccpName]
	if !ok {
		panic(fmt.Sprintf("missing required diagnostic %s", ccpName))
	}
	doAdd(ccpName, ccpValue)
	delete(diagnosticNameToValue, ccpName)

	// Add all remaining diagnostics to the HistogramSet.
	for name, value := range diagnosticNameToValue {
		doAdd(name, value)
	}
}

// writeToLogDog writes content to a LogDog stream named streamName.  Returns
// the number of bytes written. If the write fails, an error is returned with a
// byte count of 0.
func writeToLogDog(streamName string, content []byte) (int, error) {
	boot, err := bootstrap.Get()
	if err != nil {
		return 0, err
	}

	stream, err := boot.Client.NewStream(streamproto.Flags{
		Name:      streamproto.StreamNameFlag(streamName),
		Timestamp: clockflag.Time(time.Now()),
		// For now, all Fuchsia benchmark output is JSON.
		ContentType: "application/histogram-set+json",
		Type:        streamproto.StreamType(logpb.StreamType_TEXT),
	})
	defer stream.Close()

	if err != nil {
		return 0, err
	}

	return stream.Write(content)
}
