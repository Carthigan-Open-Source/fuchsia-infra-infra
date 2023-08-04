// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package cipd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func InstallPy2(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "cipd", "init", dir, "-force")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("cipd init failed: %w", err)
	}

	pkgs := []struct {
		name    string
		version string
		binDir  string
	}{
		{
			name:    "infra/tools/luci/vpython/${platform}",
			version: "git_revision:3d6ee7542a04be92a48ff1c5dc28cb3c5c15dd00",
			binDir:  "",
		},
		{
			name:    "infra/3pp/tools/cpython/${platform}",
			version: "version:2@2.7.18.chromium.44",
			binDir:  "bin",
		},
	}

	var binDirs []string
	for _, pkg := range pkgs {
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
