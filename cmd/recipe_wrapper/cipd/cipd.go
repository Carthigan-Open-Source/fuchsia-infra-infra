// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package cipd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"go.chromium.org/luci/cipd/client/cipd/reader"
)

type Package struct {
	name    string
	version string
	binDir  string
}

var (
	VPythonPkg = Package{
		name:    "infra/tools/luci/vpython/${platform}",
		version: "git_revision:3d6ee7542a04be92a48ff1c5dc28cb3c5c15dd00",
		binDir:  "",
	}
	CPythonPkg = Package{
		name:    "infra/3pp/tools/cpython/${platform}",
		version: "version:2@2.7.18.chromium.44",
		binDir:  "bin",
	}
)

func Install(ctx context.Context, dir string, packages ...Package) ([]string, error) {
	cmd := exec.CommandContext(ctx, "cipd", "init", dir, "-force")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cipd init failed: %w", err)
	}

	var binDirs []string
	for _, pkg := range packages {
		cmd := exec.CommandContext(ctx, "cipd", "install", pkg.name, pkg.version, "-root", dir)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("failed to install %s: %w", pkg.name, err)
		}
		binDirs = append(binDirs, filepath.Join(dir, pkg.binDir))
	}
	return binDirs, nil
}

type DeferredStep struct {
	Name        string            `json:"name"`
	Command     []string          `json:"command"`
	Environment map[string]string `json:"environment"`
}

type deferredSteps struct {
	Steps []DeferredStep `json:"steps"`
}

func ParseDeferredSteps(data io.Reader) ([]DeferredStep, error) {
	d, err := io.ReadAll(data)
	if err != nil {
		return nil, err
	}
	var steps deferredSteps
	if err := json.Unmarshal(d, &steps); err != nil {
		return nil, err
	}

	return steps.Steps, nil
}

// NameFromPkg takes a CIPD package and retrieves its name.
// Requires unzipping the package, can be expensive for larger
// packages.
func NameFromPkg(ctx context.Context, path string) (string, error) {
	pkg, err := reader.OpenInstanceFile(ctx, path, reader.OpenInstanceOpts{VerificationMode: reader.SkipHashVerification})
	if err != nil {
		return "", fmt.Errorf("couldn't open package: %w", err)
	}
	return pkg.Pin().PackageName, nil
}
