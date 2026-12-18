// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.fuchsia.dev/infra/rbetree"
	"go.fuchsia.dev/infra/rbetree/rbetreetest"
)

func TestImportCIPD(t *testing.T) {
	t.Parallel()
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	dir := t.TempDir()
	archive := filepath.Join(dir, "tool.cipd")
	const pkgName = "fuchsia/tools/sample/linux-amd64"
	data := strings.Repeat("data", 2<<20) // 8 MiB: uploaded from a temporary file
	iid := rbetreetest.WriteCIPDArchive(t, archive, pkgName, "", []rbetreetest.CIPDEntry{
		{Name: "bin/tool", Body: "#!/bin/sh\necho hi\n", Mode: 0o755},
		{Name: "bin/tool-link", Body: "tool", Symlink: true},
		{Name: "share/data", Body: data},
	})
	url := "file://" + filepath.Join(dir, "tool.pb.zst")
	importArgs := append([]string{"import-cipd", "-cipd-package", pkgName, "-cipd-instance-id", iid,
		"-rbe-instance", "projects/p/instances/i", "-url", url}, connFlags...)

	summary := filepath.Join(dir, "import.json")
	digest := runCLI(t, nil, append(importArgs, "-cipd-archive", archive, "-json-output", summary)...)
	var res importCIPDSummary
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	if !res.Created || res.UploadedBlobs != 2 || res.TreeDigest.String() != digest || res.Package != pkgName || res.InstanceID != iid {
		t.Errorf("-json-output: %+v, stdout %s", res, digest)
	}

	// Importing again reads neither the archive nor the manifest's blobs.
	if got := runCLI(t, nil, append(importArgs, "-cipd-archive", filepath.Join(dir, "absent.cipd"), "-verify-cas")...); got != digest {
		t.Errorf("second import printed %s, want %s", got, digest)
	}

	// inspect prints the manifest with nested directories, files, and symlinks resolved.
	inspected := runCLI(t, nil, "inspect", "-url", url)
	var gotManifest rbetree.Manifest
	if err := json.Unmarshal([]byte(inspected), &gotManifest); err != nil {
		t.Fatalf("inspect invalid JSON (%v):\n%s", err, inspected)
	}
	if gotManifest.RBEInstance != "projects/p/instances/i" || gotManifest.Tree == nil {
		t.Fatalf("inspect = %+v, want RBEInstance and Tree", gotManifest)
	}
	if len(gotManifest.Tree.Root.Directories) != 2 || gotManifest.Tree.Root.Directories[0].Name != "bin" || gotManifest.Tree.Root.Directories[1].Name != "share" {
		t.Fatalf("inspect directories = %+v, want [bin share]", gotManifest.Tree.Root.Directories)
	}
	binDir := gotManifest.Tree.Root.Directories[0]
	if len(binDir.Files) != 1 || binDir.Files[0].Name != "tool" || !binDir.Files[0].IsExecutable || len(binDir.Symlinks) != 1 || binDir.Symlinks[0].Target != "tool" {
		t.Errorf("inspect bin/ = %+v, want executable tool and symlink -> tool", binDir)
	}

	dest := filepath.Join(t.TempDir(), "tool")
	runCLI(t, nil, append([]string{"materialize", "-url", url, "-dir", dest, "-eager", "*"}, connFlags...)...)
	if fi, err := os.Stat(filepath.Join(dest, "bin/tool")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("bin/tool: %v, %v", fi, err)
	}
	if target, err := os.Readlink(filepath.Join(dest, "bin/tool-link")); err != nil || target != "tool" {
		t.Errorf("bin/tool-link -> %q, %v", target, err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "share/data")); err != nil || string(got) != data {
		t.Errorf("share/data: %d bytes, %v", len(got), err)
	}
}
