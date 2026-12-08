// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

type overlapCAS struct {
	blobs        map[Digest][]byte
	missing      map[Digest]bool
	onMissing    func(ctx context.Context)
	onDownload   func(ctx context.Context)
	downloadHits int
}

func (c *overlapCAS) MissingBlobs(ctx context.Context, digests []Digest) ([]Digest, error) {
	if c.onMissing != nil {
		c.onMissing(ctx)
	}
	var out []Digest
	for _, d := range digests {
		if c.missing[d] {
			out = append(out, d)
		}
	}
	return out, nil
}

func (c *overlapCAS) UploadIfMissing(context.Context, []UploadEntry) (int, int64, error) {
	return 0, 0, nil
}

func (c *overlapCAS) ReadBlob(_ context.Context, d Digest) ([]byte, error) {
	b, ok := c.blobs[d]
	if !ok {
		return nil, errors.New("not found")
	}
	return b, nil
}

func (c *overlapCAS) DownloadFiles(ctx context.Context, destDir string, files []DownloadFile) error {
	c.downloadHits++
	if c.onDownload != nil {
		c.onDownload(ctx)
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, ok := c.blobs[f.Digest]
		if !ok {
			return errors.New("missing blob")
		}
		if err := writeRegular(filepath.Join(destDir, filepath.FromSlash(f.RelPath)), data, f.IsExecutable); err != nil {
			return err
		}
	}
	return nil
}

func TestFetchAndMaterializeByKeyOverlapAndCleanup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bodyA := []byte("ninja rule\n")
	bodyB := []byte("stub payload\n")
	dgA, dgB := DigestBytes(bodyA), DigestBytes(bodyB)
	tree := &Tree{
		Root: Directory{
			Files: []FileNode{
				{Name: "build.ninja", Digest: dgA},
				{Name: "obj.o", Digest: dgB},
			},
			Symlinks: []SymlinkNode{{Name: "link.o", Target: "obj.o"}},
		},
	}
	treeBlob, err := MarshalTree(tree, true)
	if err != nil {
		t.Fatal(err)
	}
	treeDigest := DigestBytes(treeBlob)

	idxDir := t.TempDir()
	idx, err := OpenIndex(ctx, "file://"+idxDir, IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	if _, err := idx.Publish(ctx, "k", IndexEntry{RBEInstance: "inst", TreeDigest: treeDigest}); err != nil {
		t.Fatal(err)
	}

	// 1. Prove MissingBlobs and Materialize run concurrently when destDir is absent.
	inMissing := make(chan struct{})
	inDownload := make(chan struct{})
	cas := &overlapCAS{
		blobs: map[Digest][]byte{treeDigest: treeBlob, dgA: bodyA, dgB: bodyB},
		onMissing: func(ctx context.Context) {
			close(inMissing)
			select {
			case <-inDownload:
			case <-ctx.Done():
			}
		},
		onDownload: func(ctx context.Context) {
			close(inDownload)
			select {
			case <-inMissing:
			case <-ctx.Done():
			}
		},
	}
	dest := filepath.Join(t.TempDir(), "fresh")
	mtime := time.Unix(1700000000, 0)
	opts := MaterializeOptions{
		ClampMtime:     &mtime,
		DirectDownload: func(rel string, _ FileNode) bool { return rel == "build.ninja" },
		SetXattr:       func(string, string, []byte) error { return nil },
	}
	openCAS := func(context.Context, string) (CASClient, error) { return cas, nil }
	if _, _, _, err := FetchAndMaterializeByKey(ctx, openCAS, []TreeIndex{idx}, "k", dest, opts); err != nil {
		t.Fatalf("concurrent FetchAndMaterializeByKey: %v", err)
	}
	gotA, err := os.ReadFile(filepath.Join(dest, "build.ninja"))
	if err != nil || string(gotA) != string(bodyA) {
		t.Fatalf("build.ninja = %q, %v", gotA, err)
	}

	// 2. Evicted CAS blob on absent destDir: returns ErrNoUsableTree and removes destDir.
	casEvicted := &overlapCAS{
		blobs:   map[Digest][]byte{treeDigest: treeBlob, dgA: bodyA},
		missing: map[Digest]bool{dgB: true},
	}
	destAbsent := filepath.Join(t.TempDir(), "absent")
	_, _, _, err = FetchAndMaterializeByKey(ctx, func(context.Context, string) (CASClient, error) { return casEvicted, nil }, []TreeIndex{idx}, "k", destAbsent, opts)
	if !errors.Is(err, ErrNoUsableTree) {
		t.Fatalf("evicted absent destDir: got err=%v, want ErrNoUsableTree", err)
	}
	if _, statErr := os.Lstat(destAbsent); !os.IsNotExist(statErr) {
		t.Fatalf("evicted absent destDir still exists: %v", statErr)
	}

	// 3. Evicted CAS blob on pre-existing empty destDir: leaves destDir empty and preserves its inode.
	destEmpty := t.TempDir()
	stBefore := destEmpty
	fiBefore, err := os.Lstat(stBefore)
	if err != nil {
		t.Fatal(err)
	}
	inoBefore := fiBefore.Sys().(*syscall.Stat_t).Ino
	_, _, _, err = FetchAndMaterializeByKey(ctx, func(context.Context, string) (CASClient, error) { return casEvicted, nil }, []TreeIndex{idx}, "k", destEmpty, opts)
	if !errors.Is(err, ErrNoUsableTree) {
		t.Fatalf("evicted empty destDir: got err=%v, want ErrNoUsableTree", err)
	}
	fiAfter, err := os.Lstat(destEmpty)
	if err != nil {
		t.Fatalf("empty destDir removed: %v", err)
	}
	if fiAfter.Sys().(*syscall.Stat_t).Ino != inoBefore {
		t.Fatalf("empty destDir inode changed")
	}
	if entries, _ := os.ReadDir(destEmpty); len(entries) != 0 {
		t.Fatalf("empty destDir has leftover entries: %v", entries)
	}

	// 4. Evicted CAS blob on non-empty destDir (overlay): never starts Download and preserves existing file.
	destOverlay := t.TempDir()
	keepPath := filepath.Join(destOverlay, "keep.txt")
	os.WriteFile(keepPath, []byte("precious"), 0o644)
	casOverlay := &overlapCAS{
		blobs:   map[Digest][]byte{treeDigest: treeBlob, dgA: bodyA},
		missing: map[Digest]bool{dgB: true},
	}
	_, _, _, err = FetchAndMaterializeByKey(ctx, func(context.Context, string) (CASClient, error) { return casOverlay, nil }, []TreeIndex{idx}, "k", destOverlay, opts)
	if !errors.Is(err, ErrNoUsableTree) {
		t.Fatalf("evicted overlay: got err=%v, want ErrNoUsableTree", err)
	}
	if casOverlay.downloadHits != 0 {
		t.Fatalf("overlay started Download (%d hits) before MissingBlobs", casOverlay.downloadHits)
	}
	if raw, err := os.ReadFile(keepPath); err != nil || string(raw) != "precious" {
		t.Fatalf("overlay clobbered existing file: %q, %v", raw, err)
	}

	// 5. Fallback from evicted first index to healthy second index leaves no stale files.
	bodyC := []byte("fresh build.ninja\n")
	dgC := DigestBytes(bodyC)
	treeGood := &Tree{
		Root: Directory{
			Files: []FileNode{{Name: "build.ninja", Digest: dgC}},
		},
	}
	treeGoodBlob, err := MarshalTree(treeGood, true)
	if err != nil {
		t.Fatal(err)
	}
	treeGoodDigest := DigestBytes(treeGoodBlob)
	idx2Dir := t.TempDir()
	idx2, err := OpenIndex(ctx, "file://"+idx2Dir, IndexOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer idx2.Close()
	if _, err := idx2.Publish(ctx, "k", IndexEntry{RBEInstance: "inst-good", TreeDigest: treeGoodDigest}); err != nil {
		t.Fatal(err)
	}
	casGood := &overlapCAS{blobs: map[Digest][]byte{treeGoodDigest: treeGoodBlob, dgC: bodyC}}
	destFallback := filepath.Join(t.TempDir(), "fallback")
	entry, _, skipped, err := FetchAndMaterializeByKey(ctx, func(_ context.Context, inst string) (CASClient, error) {
		if inst == "inst-good" {
			return casGood, nil
		}
		return casEvicted, nil
	}, []TreeIndex{idx, idx2}, "k", destFallback, opts)
	if err != nil {
		t.Fatalf("fallback FetchAndMaterializeByKey: %v", err)
	}
	if entry.RBEInstance != "inst-good" || len(skipped) != 1 {
		t.Fatalf("fallback entry=%+v skipped=%v, want inst-good with 1 skip", entry, skipped)
	}
	if raw, err := os.ReadFile(filepath.Join(destFallback, "build.ninja")); err != nil || string(raw) != string(bodyC) {
		t.Fatalf("fallback build.ninja = %q, %v", raw, err)
	}
	if _, statErr := os.Lstat(filepath.Join(destFallback, "link.o")); !os.IsNotExist(statErr) {
		t.Fatalf("stale entry from evicted index survived fallback: %v", statErr)
	}
}
