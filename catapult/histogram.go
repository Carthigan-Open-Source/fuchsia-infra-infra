// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file

package catapult

import (
	"errors"
	"log"
	"math"

	schema "fuchsia.googlesource.com/infra/infra/perf/schema/v1"
	uuid "github.com/satori/go.uuid"
)

// Histogram is a Catapult histogram object.
//
// See https://github.com/catapult-project/catapult/blob/master/docs/histogram-set-json-format.md
// for more information on the format.
//
// TODO(kjharland): Add these missing fields as needed
//   ShortName
//   BinBoundaries
//   NanDiagnostics
//   AllBins
//   SummaryOptions
//   SampleValues
type Histogram struct {
	Name               string    `json:"name"`
	GUID               string    `json:"guid"`
	Unit               string    `json:"unit"`
	Description        string    `json:"description"`
	MaxNumSampleValues int       `json:"maxNumSampleValues"`
	NumNans            int       `json:"numNans"`
	Running            []float64 `json:"running"`
	// Diagnostics maps a Diagnostic's name to its GUID.
	//
	// These map entries communicate that the diagnostic with the given
	// name and GUID contains metadata that can help debug regressions and
	// other issues with this Histogram in the Catapult Dashboard.
	Diagnostics map[string]string `json:"diagnostics"`
}

// AddDiagnostic associates name with the given GUID in this Histogram's
// Diagnostics map.
//
// If the the new entry overwrites an existing entry, a warning is logged.
func (h *Histogram) AddDiagnostic(name string, guid string) {

	if h.Diagnostics == nil {
		h.Diagnostics = make(map[string]string)
	}

	if existing, ok := h.Diagnostics[name]; ok && existing != guid {
		log.Printf(
			"Overwriting shared Diagnostic %v in Histogram %v."+
				"($old, $new) = (%v, %v)",
			name, h.Name, existing, guid)
	}

	h.Diagnostics[name] = guid
}

// ConvertBenchmarkDataToHistograms converts a collection of Fuchsia benchmark
// variants into a list of Catapult Histograms.
func ConvertBenchmarkDataToHistograms(data []schema.BenchmarkData) ([]Histogram, error) {
	var histograms []Histogram
	for _, benchmarkData := range data {
		histogram, err := createHistogram(benchmarkData)
		if err != nil {
			return []Histogram{}, err
		}
		histograms = append(histograms, histogram)
	}

	return histograms, nil
}

// Creates a histogram from the given variant and benchmark data set.
//
// TODO(kjharland): Generalize to support non-zircon benchmarks once I have
// a better idea of how other benchmarks will be converted.
func createHistogram(d schema.BenchmarkData) (Histogram, error) {
	var sampleValues []float64
	for _, sample := range d.Samples {
		for _, value := range sample.Values {
			// All zircon benchmarks use nanoseconds. Catapult doesn't support this,
			// so convert to milliseconds instead.
			sampleValues = append(sampleValues, value/1e6)
		}
	}

	if len(sampleValues) == 0 {
		return Histogram{}, errors.New("at least one sample value required")
	}

	return Histogram{
		Name:    d.Label,
		Unit:    "ms_smallerIsBetter",
		GUID:    uuid.NewV4().String(),
		NumNans: 0, // All samples are numeric values
		// TODO(kjharland): Compute AllBins.
		MaxNumSampleValues: len(sampleValues),
		Running:            computeRunningStatistics(sampleValues),
	}, nil
}

// Computes an ordered set of 7 statistics for the given set of values:
//
// count, max, meanlogs, mean, min, sum, variance
//
// meanlogs is the mean of the logs of the absolute values of the given values.
//
// https://github.com/catapult-project/catapult/issues/4150
func computeRunningStatistics(values []float64) []float64 {
	count := float64(len(values))
	min := math.Inf(1)
	max := math.Inf(-1)
	var sum float64
	var meanlogs float64

	for i, v := range values {
		min = math.Min(min, v)
		max = math.Max(max, v)
		sum += v
		// Compute meanlogs as a cumulative moving average:
		// https://en.wikipedia.org/wiki/Moving_average
		meanlogs += (math.Log10(math.Abs(v)) - meanlogs) / float64(i+1)
	}

	mean, variance := meanVariance(values)
	return []float64{count, max, meanlogs, mean, min, sum, variance}
}

// Computes the mean and variance of the samples in vals.
func meanVariance(vals []float64) (mean, variance float64) {
	// First compute the mean.
	var sum float64
	for _, val := range vals {
		sum += val
	}

	valsCount := float64(len(vals))
	mean = sum / valsCount

	// A single value has no variance. Leave it as 0 unless there are
	// multiple values.
	if valsCount < 2 {
		return
	}

	// Compute variance using the "Two-pass algorithm". See
	// https://en.wikipedia.org/wiki/Algorithms_for_calculating_variance
	var sumOfSquaredDiffs float64

	for _, val := range vals {
		sumOfSquaredDiffs += (val - mean) * (val - mean)
	}
	variance = sumOfSquaredDiffs / (valsCount - 1)

	return
}
