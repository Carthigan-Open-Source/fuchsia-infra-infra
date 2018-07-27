// Copyright 2018 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
package testexec

import (
	"encoding/json"
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
)

// TestSpec is the specification for a single test.
type TestSpec struct {
	// Test is the test that this specuration is for.
	Test `json:"test"`

	// Device is the device environment that the test requires.
	Device DeviceSpec `json:"device,omitempty"`
}

// Validate performs basic schema validation on the TestSpec and returns
// an error if validation fails.

//
// This should be performed after decoding and before usage to ensure the
// invariants of the structure are upheld.
//
// TODO(mknyszek): Consider making this an actual JSON schema and validate against that.
// TODO(mknyszek): Don't validate platform policy here once we have it implemented
// for the input to this tool.
func (c *TestSpec) Validate(testArch string, platforms TestDevicePlatforms) error {
	if err := c.Test.Validate(); err != nil {
		return err
	}
	return c.Device.Validate(testArch, platforms)
}

// Test encapsulates details about a particular test.
type Test struct {
	// Location must be a reference to a test. One example of a reference to a test
	// is a filesystem path. Another could be a Fuchsia URI.
	// This is a required field.
	Location string `json:"location"`
}

// Validate performs basic schema validation on the Test.
//
// This should be performed after decoding and before usage to ensure the
// invariants of the structure are upheld.
func (t *Test) Validate() error {
	if t.Location == "" {
		return fmt.Errorf("Test must have non-empty location")
	}
	return nil
}

// DeviceSpec describes the device environment a test requires.
//
// This type must contain only types that are allowed to be used as map keys (i.e.
// all types must be comparable, https://golang.org/ref/spec#Comparison_operators).
type DeviceSpec struct {
	// Type represents the class of device the test should run on.
	// This is a required field.
	Type string `json:"type"`
}

// Validate performs basic schema validation on the DeviceSpec.
//
// This should be performed after decoding and before usage to ensure the
// invariants of the structure are upheld.
func (ds *DeviceSpec) Validate(testArch string, platforms TestDevicePlatforms) error {
	platform, ok := platforms.Get(ds.Type)
	if !ok {
		return fmt.Errorf("unknown device type %q", ds.Type)
	}
	if platform.Arch != "*" && testArch != platform.Arch {
		return fmt.Errorf("invalid arch %q for device type %q found", testArch, ds.Type)
	}
	return nil
}

// LoadTestSpecsInDir searches a directory (non-recursively) for test specs then loads
// and parses them.
//
// Fails if it finds a file in the directory which is not a directory but cannot be opened
// or parsed.
func LoadTestSpecsInDir(specDir string) ([]TestSpec, error) {
	files, err := ioutil.ReadDir(specDir)
	if err != nil {
		return nil, err
	}
	specs := make([]TestSpec, 0, len(files))
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		f, err := os.Open(filepath.Join(specDir, file.Name()))
		if err != nil {
			return nil, fmt.Errorf("failed to open %s: %s", file.Name(), err.Error())
		}
		defer f.Close()
		var spec TestSpec
		if err := json.NewDecoder(f).Decode(&spec); err != nil {
			return nil, fmt.Errorf("failed to decode %s: %s", file.Name(), err.Error())
		}
		specs = append(specs, spec)
	}
	return specs, nil
}
