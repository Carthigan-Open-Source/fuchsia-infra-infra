// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.chromium.org/luci/cipd/client/cipd/pkg"
	"go.chromium.org/luci/cipd/client/cipd/reader"

	"go.fuchsia.dev/infra/rbetree/rbetreetest"
)

const (
	testCIPDPackage = "fuchsia/tools/sample/linux-amd64"
	testCIPDVersion = ".versions/sample.cipd_version"
	testRBEInstance = "projects/p/instances/i"
)

func openTestCIPD(t *testing.T, archive, iid string) pkg.Instance {
	t.Helper()
	inst, err := reader.OpenInstanceFile(context.Background(), archive, reader.OpenInstanceOpts{VerificationMode: reader.VerifyHash, InstanceID: iid})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inst.Close(context.Background(), false) })
	return inst
}

func TestCIPDTree(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	archive := filepath.Join(dir, "sample.cipd")
	readme := strings.Repeat("abc123", 10000)
	iid := rbetreetest.WriteCIPDArchive(t, archive, testCIPDPackage, testCIPDVersion, []rbetreetest.CIPDEntry{
		{Name: "bin/tool", Body: "#!/bin/sh\necho hi\n", Mode: 0o755},
		{Name: "bin/tool-link", Body: "tool", Symlink: true},
		{Name: "share/readme.txt", Body: readme},
	})
	got, files, err := cipdTree(openTestCIPD(t, archive, iid))
	if err != nil {
		t.Fatal(err)
	}
	// .cipdpkg/ is left out; the version file is in.
	if dirs, nfiles, syms := got.Counts(); dirs != 3 || nfiles != 3 || syms != 1 || len(files) != 3 {
		t.Errorf("Counts() = %d, %d, %d with %d digests, want 3, 3, 1 with 3", dirs, nfiles, syms, len(files))
	}

	// The tree matches BuildTree of the package as CIPD deploys it.
	deployed := filepath.Join(dir, "deployed")
	for p, body := range map[string]string{
		"bin/tool":         "#!/bin/sh\necho hi\n",
		"share/readme.txt": readme,
		testCIPDVersion:    "",
	} {
		if p == testCIPDVersion {
			raw, err := json.MarshalIndent(pkg.VersionFile{PackageName: testCIPDPackage, InstanceID: iid}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			body = string(raw)
		}
		mode := os.FileMode(0o644)
		if p == "bin/tool" {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(deployed, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(deployed, p), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("tool", filepath.Join(deployed, "bin/tool-link")); err != nil {
		t.Fatal(err)
	}
	built, err := BuildTree(deployed, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want, _ := RootDigest(built.Tree)
	if d, _ := RootDigest(got); d != want {
		t.Errorf("cipdTree root digest %s, BuildTree of deployed package %s", d, want)
	}
}

func TestCIPDTreeExternalSymlink(t *testing.T) {
	t.Parallel()
	archive := filepath.Join(t.TempDir(), "sysroot.cipd")
	iid := rbetreetest.WriteCIPDArchive(t, archive, testCIPDPackage, "", []rbetreetest.CIPDEntry{
		{Name: "lib/libc.so.6", Body: "/lib/x86_64-linux-gnu/libc.so.6", Symlink: true},
	})
	if _, _, err := cipdTree(openTestCIPD(t, archive, iid)); err == nil {
		t.Error("cipdTree accepted an absolute symlink")
	}
}

// fakeCAS is a CASClient that records uploads.
type fakeCAS struct {
	mu           sync.Mutex
	blobs        map[Digest]bool
	missingCalls int
	batches      [][]UploadEntry
	uploadErr    error
}

func newFakeCAS() *fakeCAS { return &fakeCAS{blobs: map[Digest]bool{}} }

func (c *fakeCAS) MissingBlobs(_ context.Context, ds []Digest) ([]Digest, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.missingCalls++
	var out []Digest
	for _, d := range ds {
		if d != EmptyDigest && !c.blobs[d] {
			out = append(out, d)
		}
	}
	return out, nil
}

func (c *fakeCAS) UploadIfMissing(_ context.Context, entries []UploadEntry) (int, int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.batches = append(c.batches, entries)
	if c.uploadErr != nil {
		return 0, 0, c.uploadErr
	}
	var moved int64
	for _, e := range entries {
		data := e.Data
		if e.Path != "" {
			var err error
			if data, err = os.ReadFile(e.Path); err != nil {
				return 0, 0, err
			}
		}
		if got := DigestBytes(data); got != e.Digest {
			return 0, 0, errors.New("digest mismatch")
		}
		c.blobs[e.Digest] = true
		moved += e.Digest.SizeBytes
	}
	return len(entries), moved, nil
}

func (c *fakeCAS) ReadBlob(context.Context, Digest) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (c *fakeCAS) DownloadFiles(context.Context, string, []DownloadFile) error {
	return errors.New("not implemented")
}

func (c *fakeCAS) uploads() int {
	n := 0
	for _, b := range c.batches {
		n += len(b)
	}
	return n
}

// TestImportCIPD isn't parallel: it lowers cipdInlineMaxBytes and cipdBatchMaxBytes.
func TestImportCIPD(t *testing.T) {
	oldInline, oldBatch := cipdInlineMaxBytes, cipdBatchMaxBytes
	cipdInlineMaxBytes, cipdBatchMaxBytes = 16, 40
	t.Cleanup(func() { cipdInlineMaxBytes, cipdBatchMaxBytes = oldInline, oldBatch })

	ctx := context.Background()
	dir := t.TempDir()
	archive := filepath.Join(dir, "sample.cipd")
	iid := rbetreetest.WriteCIPDArchive(t, archive, testCIPDPackage, testCIPDVersion, []rbetreetest.CIPDEntry{
		{Name: "bin/tool", Body: "#!/bin/sh\necho hi\n", Mode: 0o755},
		{Name: "bin/tool-link", Body: "tool", Symlink: true},
		{Name: "share/a.txt", Body: "same"},
		{Name: "share/b.txt", Body: "same"},
		{Name: "share/empty", Body: ""},
		{Name: "share/big", Body: strings.Repeat("x", 100)},
		{Name: "share/c.txt", Body: "twelve bytes"},
	})
	index := OpenIndex(IndexOptions{NoAuth: true})
	url := "file://" + filepath.Join(dir, "sample.manifest")
	opts := ImportCIPDOptions{Package: testCIPDPackage, InstanceID: iid, RBEInstance: testRBEInstance, URL: url, ArchivePath: archive}
	noArchive := opts
	noArchive.ArchivePath = filepath.Join(dir, "absent.cipd")
	cas := newFakeCAS()

	// Cold push: uploads tool, version file, a.txt (=b.txt), big and c.txt.
	res, err := ImportCIPD(ctx, cas, index, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Existed || !res.ArchiveRead || res.UniqueDigests != 5 || res.UniqueBytes != res.BytesMoved || res.MissingBlobs != 5 || res.UploadedBlobs != 5 || res.Files != 7 || res.Symlinks != 1 {
		t.Errorf("cold push: %+v", res)
	}
	for _, b := range cas.batches {
		var n int64
		for _, e := range b {
			n += e.Digest.SizeBytes
			if (e.Path != "") != (e.Digest.SizeBytes > cipdInlineMaxBytes) {
				t.Errorf("blob %s: Path %q, Data %d bytes", e.Digest, e.Path, len(e.Data))
			}
			if e.Path != "" {
				if _, err := os.Stat(e.Path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("temporary file %s left behind: %v", e.Path, err)
				}
			}
		}
		if n-b[len(b)-1].Digest.SizeBytes >= cipdBatchMaxBytes {
			t.Errorf("batch of %d bytes", n)
		}
	}
	raw, err := index.Read(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	m, err := UnmarshalManifest(raw, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := RootDigest(m.Tree); d != res.TreeDigest || m.RBEInstance != testRBEInstance || res.ManifestSHA256 != SHA256Hex(raw) {
		t.Errorf("manifest at %s has tree %s for %q, result %+v", url, d, m.RBEInstance, res)
	}

	// Published: neither CIPD nor CAS is read.
	calls, uploads := cas.missingCalls, cas.uploads()
	res2, err := ImportCIPD(ctx, cas, index, noArchive)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Created || !res2.Existed || res2.ArchiveRead || res2.TreeDigest != res.TreeDigest || cas.missingCalls != calls {
		t.Errorf("published push: %+v", res2)
	}

	// -verify-cas with everything in CAS: CAS is checked but CIPD isn't read.
	noArchive.VerifyCAS = true
	if res2, err = ImportCIPD(ctx, cas, index, noArchive); err != nil {
		t.Fatal(err)
	}
	if res2.ArchiveRead || res2.MissingBlobs != 0 || cas.missingCalls != calls+1 || cas.uploads() != uploads {
		t.Errorf("verified push: %+v", res2)
	}

	// -verify-cas after CAS evicted two blobs: re-uploads only those.
	delete(cas.blobs, DigestBytes([]byte("same")))
	delete(cas.blobs, DigestBytes([]byte(strings.Repeat("x", 100))))
	opts.VerifyCAS = true
	if res2, err = ImportCIPD(ctx, cas, index, opts); err != nil {
		t.Fatal(err)
	}
	if res2.Created || !res2.ArchiveRead || res2.MissingBlobs != 2 || res2.UploadedBlobs != 2 || len(cas.blobs) != 5 {
		t.Errorf("healing push: %+v", res2)
	}
	if raw2, _ := index.Read(ctx, url); string(raw2) != string(raw) {
		t.Error("healing push rewrote the manifest")
	}

	t.Run("manifest of another tree", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "other.cipd")
		otherIID := rbetreetest.WriteCIPDArchive(t, other, testCIPDPackage, "", []rbetreetest.CIPDEntry{{Name: "f", Body: "other"}})
		otherOpts := ImportCIPDOptions{Package: testCIPDPackage, InstanceID: otherIID, RBEInstance: testRBEInstance, URL: "file://" + filepath.Join(t.TempDir(), "m"), ArchivePath: other}
		if _, err := ImportCIPD(ctx, cas, index, otherOpts); err != nil {
			t.Fatal(err)
		}
		delete(cas.blobs, DigestBytes([]byte("other")))
		uploads := cas.uploads()
		tampered := opts
		tampered.URL = otherOpts.URL
		if _, err := ImportCIPD(ctx, cas, index, tampered); err == nil || !strings.Contains(err.Error(), "has tree") {
			t.Errorf("got %v, want a tree mismatch", err)
		}
		if cas.uploads() != uploads {
			t.Error("uploaded blobs for a mismatched manifest")
		}
	})

	t.Run("manifest for another RBE instance", func(t *testing.T) {
		wrong := opts
		wrong.RBEInstance = "projects/p/instances/other"
		if _, err := ImportCIPD(ctx, cas, index, wrong); err == nil || !strings.Contains(err.Error(), "RBE instance") {
			t.Errorf("got %v, want an RBE instance mismatch", err)
		}
	})

	t.Run("upload error", func(t *testing.T) {
		failing := newFakeCAS()
		failing.uploadErr = errors.New("CAS unavailable")
		o := opts
		o.URL = "file://" + filepath.Join(t.TempDir(), "m")
		if _, err := ImportCIPD(ctx, failing, index, o); !errors.Is(err, failing.uploadErr) {
			t.Errorf("got %v, want %v", err, failing.uploadErr)
		}
		if _, err := index.Read(ctx, o.URL); !errors.Is(err, ErrNotPublished) {
			t.Errorf("manifest published after a failed upload: %v", err)
		}
	})

	t.Run("wrong archive", func(t *testing.T) {
		o := opts
		o.URL = "file://" + filepath.Join(t.TempDir(), "m")
		o.Package = "fuchsia/tools/other/linux-amd64"
		if _, err := ImportCIPD(ctx, newFakeCAS(), index, o); err == nil || !strings.Contains(err.Error(), "is for package") {
			t.Errorf("wrong package: got %v", err)
		}
		bad := filepath.Join(t.TempDir(), "bad.cipd")
		raw, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)-1] ^= 0xff
		if err := os.WriteFile(bad, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		o = opts
		o.URL = "file://" + filepath.Join(t.TempDir(), "m")
		o.ArchivePath = bad
		if _, err := ImportCIPD(ctx, newFakeCAS(), index, o); !reader.IsCorruptionError(err) {
			t.Errorf("tampered archive: got %v, want a corruption error", err)
		}
	})
}
