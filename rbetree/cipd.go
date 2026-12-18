// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/cipd/client/cipd"
	"go.chromium.org/luci/cipd/client/cipd/fs"
	"go.chromium.org/luci/cipd/client/cipd/pkg"
	"go.chromium.org/luci/cipd/client/cipd/reader"
	"go.chromium.org/luci/cipd/common"
)

// DefaultCIPDServiceURL is the production CIPD backend.
const DefaultCIPDServiceURL = "https://chrome-infra-packages.appspot.com"

// Missing CIPD files of up to cipdInlineMaxBytes are read into memory for
// upload; larger ones are copied to temporary files. Each UploadIfMissing call
// carries about cipdBatchMaxBytes (plus at most one file) of contents.
var (
	cipdInlineMaxBytes int64 = 4 << 20
	cipdBatchMaxBytes  int64 = 64 << 20
)

// CIPDOptions configures how ImportCIPD fetches a package instance from CIPD.
type CIPDOptions struct {
	ServiceURL   string       // defaults to DefaultCIPDServiceURL
	Auth         auth.Options // LUCI auth defaults (optional)
	CredFile     string       // service account JSON key
	ActAsAccount string       // service account to impersonate
	NoAuth       bool         // anonymous requests
}

// ImportCIPDOptions configures ImportCIPD.
type ImportCIPDOptions struct {
	// Package and InstanceID name the CIPD package instance to push.
	Package    string
	InstanceID string

	// RBEInstance is the REAPI v2 instance of cas, which the manifest records.
	RBEInstance string

	// URL is where the manifest of the package's tree is published.
	URL string

	// ArchivePath is a local copy of the .cipd archive. If it is empty,
	// ImportCIPD fetches the archive as configured by CIPD when it needs it.
	ArchivePath string
	CIPD        CIPDOptions

	// VerifyCAS makes ImportCIPD check that CAS still has every file of a
	// manifest already published at URL, and upload the missing ones from the
	// package.
	VerifyCAS bool
}

// ImportCIPDResult summarizes a ImportCIPD.
type ImportCIPDResult struct {
	// TreeDigest is the REAPI digest of the tree's root Directory.
	TreeDigest     Digest `json:"tree_digest"`
	ManifestSHA256 string `json:"manifest_sha256"`
	ManifestBytes  int64  `json:"manifest_bytes"`
	// Existed reports that a manifest was already published at URL, and
	// Created that ImportCIPD published one.
	Existed bool `json:"existed"`
	Created bool `json:"created"`
	// ArchiveRead reports that ImportCIPD fetched or opened the CIPD archive.
	ArchiveRead bool `json:"archive_read"`
	Directories int  `json:"directories"`
	Files       int  `json:"files"`
	Symlinks    int  `json:"symlinks"`
	// UniqueDigests and UniqueBytes count the distinct non-empty files.
	UniqueDigests int   `json:"unique_digests"`
	UniqueBytes   int64 `json:"unique_bytes"`
	MissingBlobs  int   `json:"missing_blobs"`
	UploadedBlobs int   `json:"uploaded_blobs"`
	BytesMoved    int64 `json:"bytes_moved"`
}

func (r *ImportCIPDResult) describe(t *Tree, manifest []byte) error {
	d, err := RootDigest(t)
	if err != nil {
		return err
	}
	r.TreeDigest, r.ManifestSHA256, r.ManifestBytes = d, SHA256Hex(manifest), int64(len(manifest))
	r.Directories, r.Files, r.Symlinks = t.Counts()
	r.UniqueDigests, r.UniqueBytes = 0, 0
	for _, d := range fileDigests(t) {
		if d != EmptyDigest {
			r.UniqueDigests++
			r.UniqueBytes += d.SizeBytes
		}
	}
	return nil
}

// ImportCIPD publishes the tree of a CIPD package instance, as CIPD deploys it,
// at opts.URL. It verifies the archive against the instance ID and package
// name, uploads the files RBE CAS is missing straight from the archive, and
// only then creates the manifest at opts.URL, which it never overwrites.
//
// If a manifest is already published at opts.URL, ImportCIPD only checks that it
// is a valid manifest for opts.RBEInstance, unless opts.VerifyCAS is set: then
// it also checks that CAS has the manifest's files and, if any are missing,
// that the package's tree matches the manifest before uploading them.
func ImportCIPD(ctx context.Context, cas CASClient, index *Index, opts ImportCIPDOptions) (*ImportCIPDResult, error) {
	if opts.RBEInstance == "" {
		return nil, errors.New("RBE instance is required")
	}
	pin := common.Pin{PackageName: opts.Package, InstanceID: opts.InstanceID}
	if err := common.ValidatePin(pin, common.KnownHash); err != nil {
		return nil, fmt.Errorf("invalid CIPD pin %s: %w", pin, err)
	}
	res := &ImportCIPDResult{}

	var existing *Tree
	raw, err := index.Read(ctx, opts.URL)
	switch {
	case errors.Is(err, ErrNotPublished):
	case err != nil:
		return nil, err
	default:
		m, err := UnmarshalManifest(raw, ValidateOptions{})
		if err != nil {
			return nil, fmt.Errorf("manifest at %s: %w", opts.URL, err)
		}
		if m.RBEInstance != opts.RBEInstance {
			return nil, fmt.Errorf("manifest at %s is for RBE instance %q, not %q", opts.URL, m.RBEInstance, opts.RBEInstance)
		}
		res.Existed = true
		if err := res.describe(m.Tree, raw); err != nil {
			return nil, err
		}
		if !opts.VerifyCAS {
			return res, nil
		}
		missing, err := cas.MissingBlobs(ctx, fileDigests(m.Tree))
		if err != nil {
			return nil, err
		}
		if res.MissingBlobs = len(missing); len(missing) == 0 {
			return res, nil
		}
		existing = m.Tree
	}

	archive := opts.ArchivePath
	if archive == "" {
		tmp, err := os.MkdirTemp("", "casfs-tree-cipd-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		archive = filepath.Join(tmp, "instance.cipd")
		if err := fetchCIPDArchive(ctx, pin, archive, opts.CIPD); err != nil {
			return nil, err
		}
	}
	inst, err := reader.OpenInstanceFile(ctx, archive, reader.OpenInstanceOpts{
		VerificationMode: reader.VerifyHash,
		InstanceID:       pin.InstanceID,
	})
	if err != nil {
		return nil, fmt.Errorf("open CIPD archive %s: %w", archive, err)
	}
	defer inst.Close(ctx, false)
	res.ArchiveRead = true
	if got := inst.Pin().PackageName; got != pin.PackageName {
		return nil, fmt.Errorf("CIPD archive is for package %q, not %q", got, pin.PackageName)
	}
	tree, files, err := cipdTree(inst)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		got, err := RootDigest(tree)
		if err != nil {
			return nil, err
		}
		if got != res.TreeDigest || existing.Relocation != nil {
			return nil, fmt.Errorf("manifest at %s has tree %s, but CIPD instance %s has tree %s", opts.URL, res.TreeDigest, pin, got)
		}
	}

	missing, err := cas.MissingBlobs(ctx, slices.SortedFunc(maps.Keys(files), compareDigests))
	if err != nil {
		return nil, err
	}
	res.MissingBlobs = len(missing)
	if res.UploadedBlobs, res.BytesMoved, err = uploadCIPDFiles(ctx, cas, files, missing); err != nil {
		return nil, err
	}
	if existing != nil {
		return res, nil
	}

	manifest, err := MarshalManifest(Manifest{RBEInstance: opts.RBEInstance, Tree: tree})
	if err != nil {
		return nil, err
	}
	if res.Created, err = index.Create(ctx, opts.URL, manifest); err != nil {
		return nil, err
	}
	return res, res.describe(tree, manifest)
}

func compareDigests(a, b Digest) int {
	return cmp.Or(cmp.Compare(a.Hash, b.Hash), cmp.Compare(a.SizeBytes, b.SizeBytes))
}

// fetchCIPDArchive downloads the archive of pin from CIPD to destPath.
func fetchCIPDArchive(ctx context.Context, pin common.Pin, destPath string, opts CIPDOptions) error {
	httpClient := http.DefaultClient
	if !opts.NoAuth {
		var err error
		httpClient, err = newAuthenticator(ctx, opts.Auth, opts.CredFile, opts.ActAsAccount).Client()
		if err != nil {
			return fmt.Errorf("CIPD auth: %w", err)
		}
	}
	client, err := cipd.NewClient(cipd.ClientOptions{
		ServiceURL:          cmp.Or(opts.ServiceURL, DefaultCIPDServiceURL),
		AuthenticatedClient: httpClient,
		AnonymousClient:     http.DefaultClient,
	})
	if err != nil {
		return fmt.Errorf("open CIPD client: %w", err)
	}
	defer client.Close(ctx)
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	if err := client.FetchInstanceTo(ctx, pin, f); err != nil {
		f.Close()
		return fmt.Errorf("fetch CIPD instance %s: %w", pin, err)
	}
	return f.Close()
}

// cipdTree returns the tree of the files CIPD deploys from inst: all but
// .cipdpkg/*, including the version_file CIPD writes if the package declares
// one. It also returns one archive file for each distinct non-empty digest.
// Symlinks must stay inside the package.
func cipdTree(inst pkg.Instance) (*Tree, map[Digest]fs.File, error) {
	root := newCIPDDir()
	files := map[Digest]fs.File{}
	h := sha256.New()
	for _, f := range inst.Files() {
		name := f.Name()
		if name == pkg.ServiceDir || strings.HasPrefix(name, pkg.ServiceDir+"/") {
			continue
		}
		if !fs.IsCleanSlashPath(name) {
			return nil, nil, fmt.Errorf("CIPD archive has invalid path %q", name)
		}
		parts := strings.Split(name, "/")
		dir := root
		for _, seg := range parts[:len(parts)-1] {
			child, ok := dir.dirs[seg]
			if !ok {
				if dir.has(seg) {
					return nil, nil, fmt.Errorf("CIPD archive path %q is under a non-directory", name)
				}
				child = newCIPDDir()
				dir.dirs[seg] = child
			}
			dir = child
		}
		base := parts[len(parts)-1]
		if dir.has(base) {
			return nil, nil, fmt.Errorf("CIPD archive has duplicate path %q", name)
		}
		if f.Symlink() {
			target, err := f.SymlinkTarget()
			if err != nil {
				return nil, nil, fmt.Errorf("CIPD archive symlink %q: %w", name, err)
			}
			dir.symlinks[base] = SymlinkNode{Name: base, Target: target}
			continue
		}
		h.Reset()
		n, err := copyCIPDFile(h, f)
		if err != nil {
			return nil, nil, err
		}
		d := Digest{Hash: hex.EncodeToString(h.Sum(nil)), SizeBytes: n}
		dir.files[base] = FileNode{Name: base, Digest: d, IsExecutable: f.Executable()}
		if d != EmptyDigest {
			files[d] = f
		}
	}
	t := &Tree{Root: root.build("")}
	if err := t.Validate(); err != nil {
		return nil, nil, fmt.Errorf("CIPD package tree: %w", err)
	}
	return t, files, nil
}

// copyCIPDFile copies the archive file f to w and returns its size.
func copyCIPDFile(w io.Writer, f fs.File) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("CIPD archive file %q: %w", f.Name(), err)
	}
	defer rc.Close()
	n, err := io.Copy(w, rc)
	if err != nil {
		return 0, fmt.Errorf("CIPD archive file %q: %w", f.Name(), err)
	}
	if uint64(n) != f.Size() {
		return 0, fmt.Errorf("CIPD archive file %q has %d bytes, header says %d", f.Name(), n, f.Size())
	}
	return n, nil
}

// uploadCIPDFiles uploads the archive files with the missing digests in batches
// of about cipdBatchMaxBytes, holding files of up to cipdInlineMaxBytes in
// memory and copying larger ones to temporary files. It checks each file's
// digest again as it reads it.
func uploadCIPDFiles(ctx context.Context, cas CASClient, files map[Digest]fs.File, missing []Digest) (uploaded int, moved int64, err error) {
	if len(missing) == 0 {
		return 0, 0, nil
	}
	tmp, err := os.MkdirTemp("", "casfs-tree-cipd-blobs-*")
	if err != nil {
		return 0, 0, err
	}
	defer os.RemoveAll(tmp)

	var batch []UploadEntry
	var batchBytes int64
	flush := func() error {
		n, m, err := cas.UploadIfMissing(ctx, batch)
		uploaded, moved = uploaded+n, moved+m
		if err != nil {
			return err
		}
		for _, e := range batch {
			if e.Path != "" {
				if err := os.Remove(e.Path); err != nil {
					return err
				}
			}
		}
		batch, batchBytes = nil, 0
		return nil
	}
	missing = slices.SortedFunc(slices.Values(missing), compareDigests)
	for i, d := range missing {
		f, ok := files[d]
		if !ok {
			return uploaded, moved, fmt.Errorf("CAS is missing %s, which is not a file of the package", d)
		}
		e := UploadEntry{Digest: d}
		if d.SizeBytes <= cipdInlineMaxBytes {
			var buf bytes.Buffer
			buf.Grow(int(d.SizeBytes))
			err = copyCheckedCIPDFile(&buf, f, d)
			e.Data = buf.Bytes()
		} else {
			e.Path = filepath.Join(tmp, strconv.Itoa(i))
			err = spillCIPDFile(e.Path, f, d)
		}
		if err != nil {
			return uploaded, moved, err
		}
		batch = append(batch, e)
		if batchBytes += d.SizeBytes; batchBytes >= cipdBatchMaxBytes {
			if err := flush(); err != nil {
				return uploaded, moved, err
			}
		}
	}
	if len(batch) > 0 {
		err = flush()
	}
	return uploaded, moved, err
}

func spillCIPDFile(path string, f fs.File, d Digest) error {
	out, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := copyCheckedCIPDFile(out, f, d); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyCheckedCIPDFile copies the archive file f to w and checks that it has
// digest d.
func copyCheckedCIPDFile(w io.Writer, f fs.File, d Digest) error {
	h := sha256.New()
	n, err := copyCIPDFile(io.MultiWriter(w, h), f)
	if err != nil {
		return err
	}
	if got := (Digest{Hash: hex.EncodeToString(h.Sum(nil)), SizeBytes: n}); got != d {
		return fmt.Errorf("CIPD archive file %q has digest %s on second read, want %s", f.Name(), got, d)
	}
	return nil
}

type cipdDir struct {
	files    map[string]FileNode
	symlinks map[string]SymlinkNode
	dirs     map[string]*cipdDir
}

func newCIPDDir() *cipdDir {
	return &cipdDir{files: map[string]FileNode{}, symlinks: map[string]SymlinkNode{}, dirs: map[string]*cipdDir{}}
}

func (d *cipdDir) has(name string) bool {
	_, f := d.files[name]
	_, s := d.symlinks[name]
	_, sub := d.dirs[name]
	return f || s || sub
}

func (d *cipdDir) build(name string) Directory {
	out := Directory{Name: name}
	for _, n := range slices.Sorted(maps.Keys(d.files)) {
		out.Files = append(out.Files, d.files[n])
	}
	for _, n := range slices.Sorted(maps.Keys(d.symlinks)) {
		out.Symlinks = append(out.Symlinks, d.symlinks[n])
	}
	for _, n := range slices.Sorted(maps.Keys(d.dirs)) {
		out.Directories = append(out.Directories, d.dirs[n].build(n))
	}
	return out
}
