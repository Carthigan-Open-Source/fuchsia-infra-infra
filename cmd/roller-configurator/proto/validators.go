// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package proto

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (s *GitSubmodule) url(ctx context.Context, repoRoot string) (string, error) {
	gitmodules := filepath.Join(repoRoot, ".gitmodules")
	if _, err := os.Stat(gitmodules); err != nil {
		return "", fmt.Errorf("no .gitmodules file in repository root")
	}

	// TODO(olivernewman): Run `git config --list` once to get all submodule
	// info and cache the result instead of running a subprocess for every
	// submodule.
	cmd := exec.CommandContext(ctx, "git", "config", "--list", "--file", gitmodules)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var suffix string
		if stderr.Len() > 0 {
			suffix = fmt.Sprintf(": %s", stderr.String())
		}
		return "", fmt.Errorf("%w%s", err, suffix)
	}
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return "", fmt.Errorf("invalid `git config --list --file .gitmodules` line: %q", line)
		}
		// Assumes the submodule's path is the same as its name.
		if key == fmt.Sprintf("submodule.%s.url", s.GetPath()) {
			return val, nil
		}
	}
	return "", fmt.Errorf("no such submodule %q listed in .gitmodules", s.GetPath())
}

func (s *GitSubmodule) Validate(ctx context.Context, repoRoot string) error {
	_, err := s.url(ctx, repoRoot)
	return err
}

func (c *CIPDEnsureFile) Validate(ctx context.Context, repoRoot string) error {
	if _, err := os.Stat(filepath.Join(repoRoot, c.Path)); err != nil {
		return fmt.Errorf("no such file: %s", c.Path)
	}
	return nil
}

func (p *JiriProject) Validate(ctx context.Context, repoRoot string) error {
	if _, err := os.Stat(filepath.Join(repoRoot, p.Manifest)); err != nil {
		return fmt.Errorf("no such file: %s", p.Manifest)
	}
	// TODO(olivernewman): Check that the project name refers to a valid entry
	// in the manifest.
	return nil
}

func (p *JiriPackages) Validate(ctx context.Context, repoRoot string) error {
	for manifest := range p.PackagesByManifest {
		if _, err := os.Stat(filepath.Join(repoRoot, manifest)); err != nil {
			return fmt.Errorf("no such file: %s", manifest)
		}
	}
	// TODO(olivernewman): Check that the package names refer to valid entries
	// in the manifest.
	return nil
}
