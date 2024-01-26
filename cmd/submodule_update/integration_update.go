// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.
// integration_update uses jiri to find package and projects updates.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/google/subcommands"
	"go.fuchsia.dev/infra/cmd/submodule_update/gitutil"
	"go.fuchsia.dev/infra/cmd/submodule_update/submodule"
)

// integrationUpdateCmd is a subcommand that figure out what has changed in superpoject.
type integrationUpdateCmd struct {
	baseCmd
	updateConfig
	// Skip add and commit changes
	noCommit    bool
	jiriPath    string
	jiriGitPath string
}

// snapshotPaths is the list of snapshot paths imported from recipe.
type snapshotPaths struct {
	Ensure          string `json:"ensure"`
	InternalEnsure  string `json:"internal_ensure"`
	InternalVersion string `json:"internal_version"`
	Snapshot        string `json:"snapshot"`
	Version         string `json:"version"`
}

// config imported from json input file.
type updateConfig struct {
	Branch           string        `json:"branch"`
	Author           string        `json:"commit_author_name"`
	Email            string        `json:"commit_author_email"`
	Message          string        `json:"commit_message"`
	Project          string        `json:"project"`
	CurrentRevision  string        `json:"current_revision"`
	PreviousRevision string        `json:"previous_revision"`
	SnapshotPaths    snapshotPaths `json:"snapshot_paths"`
	SuperprojectRoot string        `json:"superproject_path"`
	JiriProjectsPath string        `json:"jiri_projects_path"`
}

func (*integrationUpdateCmd) Name() string { return "integration_update" }
func (*integrationUpdateCmd) Synopsis() string {
	return "Check integration updates."
}
func (*integrationUpdateCmd) Usage() string {
	return "Find what projects and packages changed"
}

func (p *integrationUpdateCmd) SetFlags(f *flag.FlagSet) {
	p.baseCmd.SetFlags(f)
	f.StringVar(&p.jiriPath, "jiri_path", "", "location of jiri exe")
	f.StringVar(&p.jiriGitPath, "jiri_git", "", "path to root of jiri checkout")
	f.BoolVar(&p.noCommit, "no-commit", false, "do not commit")
}

func (p *integrationUpdateCmd) Validate() error {
	if err := p.checkSuperproject(); err != nil {
		return err
	}
	return nil
}

func (p *integrationUpdateCmd) ParseJSON() error {
	// Read json inputs
	jsonInputFile, err := os.ReadFile(p.jsonInput)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(jsonInputFile, &p.updateConfig); err != nil {
		return err
	}
	if p.CurrentRevision == "" {
		return errors.New("current revision is missing")
	}
	// We don't check previous revision here, since it's not being used.
	if p.updateConfig.Branch == "" {
		return errors.New("commit branch is required")
	}
	if p.updateConfig.Project == "" {
		return errors.New("commit project is required")
	}
	if p.updateConfig.Author == "" {
		return errors.New("commit author is required")
	}
	if p.updateConfig.Email == "" {
		return errors.New("commit author email is required")
	}
	if p.updateConfig.Message == "" {
		return errors.New("commit message is required")
	}
	if p.updateConfig.JiriProjectsPath == "" {
		return errors.New("jiri projects path is required")
	}
	if p.updateConfig.SuperprojectRoot == "" {
		return errors.New("super project path is required")
	}
	return nil
}

func (p *integrationUpdateCmd) Execute(_ context.Context, _ *flag.FlagSet, _ ...any) subcommands.ExitStatus {
	if err := p.Validate(); err != nil {
		fmt.Printf("error: %s\n", err)
		return subcommands.ExitFailure
	}
	if err := p.ParseJSON(); err != nil {
		fmt.Printf("error: %s\n", err)
		return subcommands.ExitFailure
	}
	fmt.Printf("Updating superproject %s to integration.git revision %s on branch %s\n", p.updateConfig.SuperprojectRoot, p.updateConfig.CurrentRevision, p.updateConfig.Branch)
	fmt.Println()

	scm := gitutil.New(gitutil.UserNameOpt(p.updateConfig.Author), gitutil.UserEmailOpt(p.updateConfig.Email), gitutil.RootDirOpt(p.updateConfig.SuperprojectRoot))
	cipdPaths := map[string]string{
		"ensure":          p.updateConfig.SnapshotPaths.Ensure,
		"version":         p.updateConfig.SnapshotPaths.Version,
		"internalEnsure":  p.updateConfig.SnapshotPaths.InternalEnsure,
		"internalVersion": p.updateConfig.SnapshotPaths.InternalVersion,
	}

	return submodule.UpdateSuperproject(scm, p.updateConfig.Message, p.updateConfig.JiriProjectsPath, cipdPaths, p.jsonOutput, p.noCommit, p.updateConfig.SuperprojectRoot)
}
