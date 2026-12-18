// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetreetest

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"testing"

	"go.chromium.org/luci/cipd/client/cipd/pkg"
	"go.chromium.org/luci/cipd/common"
)

// CIPDEntry is a file or symlink of an archive written by WriteCIPDArchive.
type CIPDEntry struct {
	Name    string
	Body    string      // file contents or symlink target
	Mode    os.FileMode // defaults to 0644; ignored for symlinks
	Symlink bool
}

// WriteCIPDArchive writes a .cipd archive of package pkgName with entries to
// dest and returns its instance ID. If versionFile is set, the package declares
// it as its version_file.
func WriteCIPDArchive(t testing.TB, dest, pkgName, versionFile string, entries []CIPDEntry) string {
	t.Helper()
	manifest, err := json.Marshal(pkg.Manifest{
		FormatVersion: pkg.ManifestFormatVersion,
		PackageName:   pkgName,
		VersionFile:   versionFile,
		InstallMode:   pkg.InstallModeCopy,
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, body string, mode os.FileMode) {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	add(pkg.ManifestName, string(manifest), 0o644)
	for _, e := range entries {
		switch {
		case e.Symlink:
			add(e.Name, e.Body, os.ModeSymlink|0o777)
		case e.Mode == 0:
			add(e.Name, e.Body, 0o644)
		default:
			add(e.Name, e.Body, e.Mode)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(buf.Bytes())
	return common.ObjectRefToInstanceID(common.ObjectRefFromHash(h))
}
