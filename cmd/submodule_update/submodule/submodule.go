// Copyright 2023 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

// Package submodule handles analyzing and updating git submodule states.
package submodule

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"regexp"
	"sort"

	"go.fuchsia.dev/infra/cmd/submodule_update/gitutil"
)

// Submodule represents the status of  a git submodule.
type Submodule struct {
	// Name is the name of the submodule in jiri projects.
	Name string `xml:"name,attr,omitempty"`
	// Revision is the revision the submodule.
	Revision string `xml:"revision,attr,omitempty"`
	// Path is the relative path starting from the superproject root.
	Path string `xml:"path,attr,omitempty"`
	// Remote is the remote for a submodule.
	Remote string `xml:"remote,attr,omitempty"`
}

// Submodules maps Keys to Submodules.
type Submodules map[Key]Submodule

// Key is a map key for a submodule.
type Key string

// Key returns the unique Key for the project.
func (s Submodule) Key() Key {
	return Key(s.Path)
}

var submoduleStatusRe = regexp.MustCompile(`(?m)^[+\-U\s]?([0-9a-f]{40})\s([a-zA-Z0-9_.\-\/]+).*$`)

func gitSubmodules(g *gitutil.Git, cached bool) (Submodules, error) {
	gitSubmoduleStatus, err := g.SubmoduleStatus(gitutil.CachedOpt(cached))
	if err != nil {
		return nil, err
	}
	return gitSubmoduleStatusToSubmodule(g, gitSubmoduleStatus)
}

func gitSubmoduleStatusToSubmodule(g *gitutil.Git, status string) (Submodules, error) {
	var subModules = Submodules{}
	subStatus := submoduleStatusRe.FindAllStringSubmatch(status, -1)
	for _, status := range subStatus {
		// Regex fields are
		// - Full match (field 0)
		// - SHA1 (field 1)
		// - Path (field 2)
		subM := Submodule{
			Path:     status[2],
			Revision: status[1],
		}
		url, err := g.ConfigGetKeyFromFile(
			fmt.Sprintf("submodule.%s.url", subM.Path),
			".gitmodules")
		if err != nil {
			return nil, err
		}
		subM.Remote = url
		name, err := g.ConfigGetKeyFromFile(
			fmt.Sprintf("submodule.%s.name", subM.Path),
			".gitmodules")
		if err != nil {
			return nil, err
		}
		subM.Name = name
		subModules[subM.Key()] = subM
	}
	return subModules, nil
}

func addIgnoreToSubmodulesConfig(g *gitutil.Git, s Submodule) error {
	configKey := fmt.Sprintf("submodule.%s.ignore", s.Path)
	return g.ConfigAddKeyToFile(configKey, ".gitmodules", "all")
}

func addProjectNameToSubmodulesConfig(g *gitutil.Git, s Submodule) error {
	configKey := fmt.Sprintf("submodule.%s.name", s.Path)
	return g.ConfigAddKeyToFile(configKey, ".gitmodules", s.Name)
}

// jiriProjectInfo defines jiri JSON format for 'project info' output.
type jiriProjectInfo struct {
	Name string `json:"name"`
	Path string `json:"path"`

	// Relative path w.r.t to root
	RelativePath  string   `json:"relativePath"`
	Remote        string   `json:"remote"`
	Revision      string   `json:"revision"`
	CurrentBranch string   `json:"current_branch,omitempty"`
	Branches      []string `json:"branches,omitempty"`
	Manifest      string   `json:"manifest,omitempty"`
}

func jiriProjectsToSubmodule(path string) (Submodules, error) {
	jiriProjectsRaw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var jiriProjects []jiriProjectInfo
	err = json.Unmarshal(jiriProjectsRaw, &jiriProjects)
	if err != nil {
		return nil, err
	}

	var subModules = Submodules{}
	for _, project := range jiriProjects {
		// Drop "integration" and "fuchsia" (relative path "'") and not a submodule of fuchsia
		if project.RelativePath == "." || project.RelativePath == "integration" {
			continue
		}
		subM := Submodule{
			Name:     project.Name,
			Path:     project.RelativePath,
			Revision: project.Revision,
			Remote:   project.Remote,
		}
		subModules[subM.Key()] = subM
	}
	return subModules, nil
}

// DiffSubmodule structure defines the difference between the status of two submodules
type DiffSubmodule struct {
	Name        string `json:"name,omitempty"`
	Path        string `json:"path"`
	OldPath     string `json:"old_path,omitempty"`
	Revision    string `json:"revision"`
	OldRevision string `json:"old_revision,omitempty"`
	Remote      string `json:"remote,omitempty"`
}

type diffSubmodulesByPath []DiffSubmodule

func (p diffSubmodulesByPath) Len() int {
	return len(p)
}
func (p diffSubmodulesByPath) Swap(i, j int) {
	p[i], p[j] = p[j], p[i]
}
func (p diffSubmodulesByPath) Less(i, j int) bool {
	return p[i].Path < p[j].Path
}

// Diff structure enumerates the new, deleted and updated submodules when diffing between a set of submodules.
type Diff struct {
	NewSubmodules     []DiffSubmodule `json:"new_submodules"`
	DeletedSubmodules []DiffSubmodule `json:"deleted_submodules"`
	UpdatedSubmodules []DiffSubmodule `json:"updated_submodules"`
}

func (d Diff) sort() Diff {
	sort.Sort(diffSubmodulesByPath(d.NewSubmodules))
	sort.Sort(diffSubmodulesByPath(d.DeletedSubmodules))
	sort.Sort(diffSubmodulesByPath(d.UpdatedSubmodules))
	return d
}

func deleteSubmodules(g *gitutil.Git, diff []DiffSubmodule) error {
	if len(diff) == 0 {
		return nil
	}
	var submodulePaths []string
	for _, subM := range diff {
		submodulePaths = append(submodulePaths, subM.Path)
	}
	return g.Remove(submodulePaths...)
}

func addSubmodules(g *gitutil.Git, diff []DiffSubmodule) error {
	if len(diff) == 0 {
		return nil
	}
	for _, subMDiff := range diff {
		if err := g.SubmoduleAdd(subMDiff.Remote, subMDiff.Path); err != nil {
			return err
		}
		subM := Submodule{
			Name:   subMDiff.Name,
			Path:   subMDiff.Path,
			Remote: subMDiff.Remote,
		}
		// Make sure all new git submodules have project name included in config.
		if err := addProjectNameToSubmodulesConfig(g, subM); err != nil {
			return err
		}
		// Add ignore all to git submodules config to avoid project drift
		if err := addIgnoreToSubmodulesConfig(g, subM); err != nil {
			return err
		}
	}
	// Checkout all added submodules at given revision
	gs := *g
	for _, subM := range diff {
		gs.Update(gitutil.SubmoduleDirOpt(subM.Path))
		if err := gs.CheckoutBranch(subM.Revision, false); err != nil {
			return err
		}
	}
	return nil
}

func updateSubmodules(g *gitutil.Git, diff []DiffSubmodule, superprojectRoot string) error {
	if len(diff) == 0 {
		return nil
	}
	var submodulePaths []string
	for _, subM := range diff {
		// We need to fetch for every submodule that needs updating.
		subMPath := path.Join(superprojectRoot, subM.Path)
		g := gitutil.New(gitutil.RootDirOpt(subMPath))
		if err := g.Fetch("origin"); err != nil {
			return err
		}
		submodulePaths = append(submodulePaths, subM.Path)
	}
	if err := g.SubmoduleUpdate(submodulePaths, gitutil.InitOpt(true)); err != nil {
		return err
	}

	gs := *g
	for _, subM := range diff {
		gs.Update(gitutil.SubmoduleDirOpt(subM.Path))
		if err := gs.CheckoutBranch(subM.Revision, false); err != nil {
			return err
		}
	}
	return nil
}

func updateSuperprojectSubmodules(g *gitutil.Git, diff Diff, superprojectRoot string) error {
	if err := deleteSubmodules(g, diff.DeletedSubmodules); err != nil {
		return err
	}
	if err := addSubmodules(g, diff.NewSubmodules); err != nil {
		return err
	}
	return updateSubmodules(g, diff.UpdatedSubmodules, superprojectRoot)
}

// Add project name to all submodules.
func updateSubmodulesName(g *gitutil.Git, gitSubMs, jiriSubMs Submodules) error {
	for key, gitSubM := range gitSubMs {
		if _, ok := jiriSubMs[key]; ok {
			gitSubM.Name = jiriSubMs[key].Name
			if err := addProjectNameToSubmodulesConfig(g, gitSubM); err != nil {
				return err
			}
		}
	}
	return nil
}

// Add ignore = all to all submodules.
func updateSubmodulesIgnore(g *gitutil.Git, gitSubMs, jiriSubMs Submodules) error {
	for key, gitSubM := range gitSubMs {
		if _, ok := jiriSubMs[key]; ok {
			if err := addIgnoreToSubmodulesConfig(g, gitSubM); err != nil {
				return err
			}
		}
	}
	return nil
}

func getDiff(gitSubmodules, jiriSubmodules Submodules) (Diff, error) {
	diff := Diff{}
	// Get deleted submodules
	for key, s1 := range gitSubmodules {
		if s1.Name == "" {
			// Submodules that are source-of-truth in the superproject will not
			// have the `name` field set. It is only set for submodules that
			// correspond to Jiri projects. Submodules that intentionally do not
			// correspond to any Jiri project should not be deleted.
			continue
		}
		if _, ok := jiriSubmodules[key]; !ok {
			diff.DeletedSubmodules = append(diff.DeletedSubmodules, DiffSubmodule{
				Path:     s1.Path,
				Revision: s1.Revision,
				Remote:   s1.Remote,
			})
		}
	}

	// Get new and updated submodules
	for key, s2 := range jiriSubmodules {
		if s1, ok := gitSubmodules[key]; !ok {
			diff.NewSubmodules = append(diff.NewSubmodules, DiffSubmodule{
				Name:     s2.Name,
				Path:     s2.Path,
				Revision: s2.Revision,
				Remote:   s2.Remote,
			})
		} else if s1.Remote != s2.Remote {
			// If remote has changed we need to treat it as a delete/add pair.
			// Delete old submodule (with old remote)
			diff.DeletedSubmodules = append(diff.DeletedSubmodules, DiffSubmodule{
				Path:     s1.Path,
				Revision: s1.Revision,
				Remote:   s1.Remote,
			})
			// Add new submodule (with new remote)
			diff.NewSubmodules = append(diff.NewSubmodules, DiffSubmodule{
				Name:     s2.Name,
				Path:     s2.Path,
				Revision: s2.Revision,
				Remote:   s2.Remote,
			})
		} else if s1.Revision != s2.Revision {
			// Revision changed, update to new revision.
			diff.UpdatedSubmodules = append(diff.UpdatedSubmodules, DiffSubmodule{
				Name:        s2.Name,
				Path:        s2.Path,
				Revision:    s2.Revision,
				OldRevision: s1.Revision,
			})
		}
	}
	return diff.sort(), nil
}

// UpdateSuperproject updates the submodules at superProjectRoot
// to match the jiri project state
func UpdateSuperproject(jiriProjectsPath string, outputJSONPath string, superprojectRoot string) error {
	g := gitutil.New(gitutil.RootDirOpt(superprojectRoot))
	gitSubmodules, err := gitSubmodules(g, true)
	if err != nil {
		return fmt.Errorf("error getting git submodules %s", err)
	}

	jiriSubmodules, err := jiriProjectsToSubmodule(jiriProjectsPath)
	if err != nil {
		return fmt.Errorf("error parsing jiri projects %s", err)
	}

	if err := updateSubmodulesName(g, gitSubmodules, jiriSubmodules); err != nil {
		return fmt.Errorf("error adding project name to submodule config %s", err)
	}

	if err := updateSubmodulesIgnore(g, gitSubmodules, jiriSubmodules); err != nil {
		return fmt.Errorf("error adding ignore=diry to submodule config %s", err)
	}

	submoduleDiff, err := getDiff(gitSubmodules, jiriSubmodules)
	if err != nil {
		return fmt.Errorf("error diffing submodules: %s", err)
	}

	fmt.Printf("Submodule Diff:\n%+v", submoduleDiff)
	// Export submodule diff json to output json
	submoduleDiffJSON, err := json.MarshalIndent(submoduleDiff, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal submodule diff to JSON: %s", err)
	}

	if err := os.WriteFile(outputJSONPath, submoduleDiffJSON, 0644); err != nil {
		return fmt.Errorf("error writing submoduleDiffJSON to jsonoutput: %s", err)
	}

	if err := updateSuperprojectSubmodules(g, submoduleDiff, superprojectRoot); err != nil {
		return fmt.Errorf("error updating superproject: %s", err)
	}

	return nil
}
