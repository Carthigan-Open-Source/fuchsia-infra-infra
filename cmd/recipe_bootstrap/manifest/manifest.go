// Copyright 2019 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package manifest

import (
	"encoding/xml"
	"fmt"
	"io"
	"io/ioutil"
)

type manifest struct {
	XMLName     xml.Name `xml:"manifest"`
	ProjectList projects `xml:"projects"`
}

type projects struct {
	XMLName  xml.Name     `xml:"projects"`
	Projects []projectDef `xml:"project"`
}

type projectDef struct {
	XMLName  xml.Name `xml:"project"`
	Remote   string   `xml:"remote,attr"`
	Revision string   `xml:"revision,attr"`
}

// Resolve the recipes project given a manifest input.
func ResolveRecipesProject(r io.Reader, remote string) (*projectDef, error) {
	bytes, err := ioutil.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("could not read input")
	}
	var manifest manifest
	err = xml.Unmarshal(bytes, &manifest)
	if err != nil {
		return nil, fmt.Errorf("could not parse input as manifest XML")
	}
	for _, proj := range manifest.ProjectList.Projects {
		if proj.Remote != remote {
			continue
		}
		return &proj, nil
	}
	return nil, fmt.Errorf("could not find %s project", remote)
}
