// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package cipd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
)

type Executer interface {
	Exe() string
	Stdout() io.Writer
	Stderr() io.Writer
}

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

func Install(ctx context.Context, e Executer, dir string, packages ...Package) ([]string, error) {
	cmd := exec.CommandContext(ctx, e.Exe(), "init", dir, "-force")
	cmd.Stdout = e.Stdout()
	cmd.Stderr = e.Stderr()
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cipd init failed: %w", err)
	}

	var binDirs []string
	for _, pkg := range packages {
		cmd := exec.CommandContext(ctx, e.Exe(), "install", pkg.name, pkg.version, "-root", dir)
		cmd.Stdout = e.Stdout()
		cmd.Stderr = e.Stderr()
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
