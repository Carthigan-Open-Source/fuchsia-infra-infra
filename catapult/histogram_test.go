// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file
package catapult_test

import (
	"math"
	"reflect"
	"testing"

	"github.com/kr/pretty"

	. "fuchsia.googlesource.com/infra/infra/catapult"
	schema "fuchsia.googlesource.com/infra/infra/perf/schema/v1"
)

// TODO(kjharland): Add tests to handle corner cases for running statistics
//  computations.
func TestConvertVariantsToHistograms(t *testing.T) {
	// Converts the given input data.  Uses dummy GUIDs for testing.
	convert := func(data schema.BenchmarkData) ([]Histogram, error) {
		return ConvertBenchmarkDataToHistograms(data, &FakeUUIDGenerator{})
	}

	// Expects that the actual Histogram matches the expected Histogram.
	expectOutput := func(t *testing.T, input schema.BenchmarkData, expected []Histogram) {
		output, err := convert(input)
		if err != nil {
			t.Fatal("failed to create histograms:", err)
		}

		if len(output) != len(expected) {
			t.Errorf("expected output length %d. Got %d", len(expected), len(output))
		}

		for i := range output {
			if !reflect.DeepEqual(output[i], expected[i]) {
				t.Errorf(
					"output differs at index %d.\nExpected[%d]: %v.\nActual[%d]: %v",
					i, i, pretty.Sprint(expected[i]), i, pretty.Sprint(output[i]))
			}
		}
	}

	t.Run("with no sample values", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_label",
				Values: []float64{},
			}},
		}
		if _, err := convert(input); err == nil {
			t.Errorf("expected an error")
		}
	})

	t.Run("with one sample value", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_label",
				Values: []float64{5},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark_sample_label",
			GUID:               "dummy_guid_0",
			Unit:               "ms_smallerIsBetter",
			MaxNumSampleValues: 1,
			NumNans:            0,
			Running: []float64{
				1,                   // count
				5e-06,               // max
				-12.206072645530174, // meanlogs
				5e-06,               // mean
				5e-06,               // min
				5e-06,               // sum
				0,                   // variance
			},
		}})
	})

	t.Run("with two sample values", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_label",
				Values: []float64{7, 11},
			}},
		}

		expectOutput(t, input, []Histogram{{
			// Name should be BenchmarkData.Label_Sample.Label. The example data
			// is BenchmarkData.Label == "example_benchmark" and Sample.Label ==
			// "example_sample".
			Name:               "benchmark_sample_label",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 2,
			NumNans:            0,
			Running: []float64{
				2,                   // count
				11e-6,               // max
				-11.643607847037432, // meanlogs
				9e-6,                // mean
				7e-6,                // min
				1.8e-5,              // sum
				8e-12,               // variance
			},
		}})
	})

	t.Run("with greater than two sample values", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_label",
				Values: []float64{10, 20, 30, 40, 50},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark_sample_label",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 5,
			NumNans:            0,
			Running: []float64{
				5,                      // count
				5e-05,                  // max
				-10.55542711641382,     // meanlogs
				3.0000000000000004e-05, // mean
				1e-5, // min
				1.5000000000000001e-4, // sum
				2.5e-10,               // variance
			},
		}})
	})

	t.Run("when some samples have labels and others don't", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_label",
				Values: []float64{1, 2, 3},
			}, {
				Values: []float64{1, 2, 3},
			}},
		}

		if _, err := convert(input); err == nil {
			t.Error("expected an error but got nil")
		}
	})

	t.Run("when all samples have identical labels", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_a",
				Values: []float64{10, 20, 30, 40, 50},
			}, {
				Label:  "sample_a",
				Values: []float64{10, 20, 30, 40, 50},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark_sample_a",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 5,
			NumNans:            0,
			Running: []float64{
				5,                      // count
				5e-05,                  // max
				-10.55542711641382,     // meanlogs
				3.0000000000000004e-05, // mean
				1e-5, // min
				1.5000000000000001e-4, // sum
				2.5e-10,               // variance
			},
		}, {
			Name:               "benchmark_sample_a",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_1",
			MaxNumSampleValues: 5,
			NumNans:            0,
			Running: []float64{
				5,                      // count
				5e-05,                  // max
				-10.55542711641382,     // meanlogs
				3.0000000000000004e-05, // mean
				1e-5, // min
				1.5000000000000001e-4, // sum
				2.5e-10,               // variance
			},
		}})
	})

	t.Run("when all samples have different labels", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "sample_a",
				Values: []float64{10, 20, 30, 40, 50},
			}, {
				Label:  "sample_b",
				Values: []float64{10, 20, 30, 40, 50},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark_sample_a",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 5,
			NumNans:            0,
			Running: []float64{
				5,                      // count
				5e-05,                  // max
				-10.55542711641382,     // meanlogs
				3.0000000000000004e-05, // mean
				1e-5, // min
				1.5000000000000001e-4, // sum
				2.5e-10,               // variance
			},
		}, {
			Name:               "benchmark_sample_b",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_1",
			MaxNumSampleValues: 5,
			NumNans:            0,
			Running: []float64{
				5,                      // count
				5e-05,                  // max
				-10.55542711641382,     // meanlogs
				3.0000000000000004e-05, // mean
				1e-5, // min
				1.5000000000000001e-4, // sum
				2.5e-10,               // variance
			},
		}})
	})

	t.Run("when all samples are unlabeled", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				// no labels
				Values: []float64{5, 10, 15, 20, 25},
			}, {
				Values: []float64{5, 10, 15, 20, 25},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 10,
			NumNans:            0,
			Running: []float64{
				10,                     // count
				2.5e-5,                 // max
				-11.248574296973766,    // meanlogs
				1.5000000000000002e-05, // mean
				5e-06, // min
				0.00015000000000000001, // sum
				5.555555555555557e-11,  // variance
			},
		}})
	})

	t.Run("when labels contain whitespace", func(t *testing.T) {
		input := schema.BenchmarkData{
			Label: "benchmark",
			Unit:  "ns",
			Samples: []schema.Sample{{
				Label:  "whitespace label a",
				Values: []float64{0},
			}},
		}

		expectOutput(t, input, []Histogram{{
			Name:               "benchmark_whitespace_label_a",
			Unit:               "ms_smallerIsBetter",
			GUID:               "dummy_guid_0",
			MaxNumSampleValues: 1,
			NumNans:            0,
			Running:            []float64{1, 0, math.Inf(-1), 0, 0, 0, 0},
		}})
	})
}
func TestHistogram_AddDiagnostic(t *testing.T) {
	var testName, testGUID string
	var histogram Histogram

	setUp := func() {
		testName = "test-name"
		testGUID = "test-guid"
		histogram = Histogram{}
		histogram.AddDiagnostic(testName, testGUID)
	}

	t.Run("should do nothing if adding an identical name-guid pair", func(t *testing.T) {
		setUp()
		expectedDiagnostics := map[string]string{testName: testGUID}

		histogram.AddDiagnostic(testName, testGUID)

		if !reflect.DeepEqual(expectedDiagnostics, histogram.Diagnostics) {
			t.Errorf("invalid diagnostics map. Expected %v. Got %v",
				expectedDiagnostics, histogram.Diagnostics)
		}
	})

	t.Run("should add a new name-guid pair when given a unique name.", func(t *testing.T) {
		setUp()
		expectedDiagnostics := map[string]string{
			testName:         testGUID,
			"different-name": testGUID,
		}

		histogram.AddDiagnostic("different-name", testGUID)

		if !reflect.DeepEqual(expectedDiagnostics, histogram.Diagnostics) {
			t.Errorf("invalid diagnostics map. Expected %v. Got %v",
				expectedDiagnostics, histogram.Diagnostics)
		}
	})

	t.Run("should overwrite an existing name-guid pair", func(t *testing.T) {
		setUp()
		expectedDiagnostics := map[string]string{
			testName: "different-guid",
		}

		histogram.AddDiagnostic(testName, "different-guid")
		if !reflect.DeepEqual(expectedDiagnostics, histogram.Diagnostics) {
			t.Errorf("Diagnostics map was modified. Expected %v. Got %v",
				expectedDiagnostics, histogram.Diagnostics)
		}
	})
}
