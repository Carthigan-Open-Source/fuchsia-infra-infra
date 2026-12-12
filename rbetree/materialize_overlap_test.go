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
	"strings"
	"syscall"
	"testing"
	"time"

	"go.fuchsia.dev/infra/rbetree/rbetreetest"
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

func TestFetchAndMaterializeManifestOverlapAndCleanup(t *testing.T) {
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
	manifestBytes, err := MarshalManifest(Manifest{RBEInstance: "inst", Tree: tree})
	if err != nil {
		t.Fatal(err)
	}

	idxDir := t.TempDir()
	idx := OpenIndex(IndexOptions{})
	defer idx.Close()
	url1 := "file://" + filepath.Join(idxDir, "m1.pb.zst")
	if _, err := idx.Write(ctx, url1, manifestBytes); err != nil {
		t.Fatal(err)
	}

	// 1. Prove MissingBlobs and Materialize run concurrently when destDir is absent.
	inMissing := make(chan struct{})
	inDownload := make(chan struct{})
	cas := &overlapCAS{
		blobs: map[Digest][]byte{dgA: bodyA, dgB: bodyB},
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
	if _, _, _, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{url1}, dest, opts); err != nil {
		t.Fatalf("concurrent FetchAndMaterializeManifest: %v", err)
	}
	gotA, err := os.ReadFile(filepath.Join(dest, "build.ninja"))
	if err != nil || string(gotA) != string(bodyA) {
		t.Fatalf("build.ninja = %q, %v", gotA, err)
	}

	// 2. Evicted CAS blob on absent destDir: returns ErrNoUsableTree and removes destDir.
	casEvicted := &overlapCAS{
		blobs:   map[Digest][]byte{dgA: bodyA},
		missing: map[Digest]bool{dgB: true},
	}
	destAbsent := filepath.Join(t.TempDir(), "absent")
	_, _, _, err = FetchAndMaterializeManifest(ctx, func(context.Context, string) (CASClient, error) { return casEvicted, nil }, idx, []string{url1}, destAbsent, opts)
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
	_, _, _, err = FetchAndMaterializeManifest(ctx, func(context.Context, string) (CASClient, error) { return casEvicted, nil }, idx, []string{url1}, destEmpty, opts)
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
		blobs:   map[Digest][]byte{dgA: bodyA},
		missing: map[Digest]bool{dgB: true},
	}
	_, _, _, err = FetchAndMaterializeManifest(ctx, func(context.Context, string) (CASClient, error) { return casOverlay, nil }, idx, []string{url1}, destOverlay, opts)
	if !errors.Is(err, ErrNoUsableTree) {
		t.Fatalf("evicted overlay: got err=%v, want ErrNoUsableTree", err)
	}
	if casOverlay.downloadHits != 0 {
		t.Fatalf("overlay started Download (%d hits) before MissingBlobs", casOverlay.downloadHits)
	}
	if raw, err := os.ReadFile(keepPath); err != nil || string(raw) != "precious" {
		t.Fatalf("overlay clobbered existing file: %q, %v", raw, err)
	}

	// 5. Fallback from evicted first URL to healthy second URL leaves no stale files.
	bodyC := []byte("fresh build.ninja\n")
	dgC := DigestBytes(bodyC)
	treeGood := &Tree{
		Root: Directory{
			Files: []FileNode{{Name: "build.ninja", Digest: dgC}},
		},
	}
	manifestGoodBytes, err := MarshalManifest(Manifest{RBEInstance: "inst-good", Tree: treeGood})
	if err != nil {
		t.Fatal(err)
	}
	url2 := "file://" + filepath.Join(idxDir, "m2.pb.zst")
	if _, err := idx.Write(ctx, url2, manifestGoodBytes); err != nil {
		t.Fatal(err)
	}
	casGood := &overlapCAS{blobs: map[Digest][]byte{dgC: bodyC}}
	destFallback := filepath.Join(t.TempDir(), "fallback")
	usedURL, gotManifest, skipped, err := FetchAndMaterializeManifest(ctx, func(_ context.Context, inst string) (CASClient, error) {
		if inst == "inst-good" {
			return casGood, nil
		}
		return casEvicted, nil
	}, idx, []string{url1, url2}, destFallback, opts)
	if err != nil {
		t.Fatalf("fallback FetchAndMaterializeManifest: %v", err)
	}
	if usedURL != url2 || gotManifest.RBEInstance != "inst-good" || len(skipped) != 1 {
		t.Fatalf("fallback url=%q manifest=%+v skipped=%v, want %q / inst-good with 1 skip", usedURL, gotManifest, skipped, url2)
	}
	if raw, err := os.ReadFile(filepath.Join(destFallback, "build.ninja")); err != nil || string(raw) != string(bodyC) {
		t.Fatalf("fallback build.ninja = %q, %v", raw, err)
	}
	if _, statErr := os.Lstat(filepath.Join(destFallback, "link.o")); !os.IsNotExist(statErr) {
		t.Fatalf("stale entry from evicted URL survived fallback: %v", statErr)
	}
}

func TestFetchAndMaterializeManifestHardlinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and hard links")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bodyBin, bodyNinja := []byte("\x7fELFbinary"), []byte("rule r\n")
	dgBin, dgNinja := DigestBytes(bodyBin), DigestBytes(bodyNinja)
	tree := &Tree{Root: Directory{
		Directories: []Directory{
			{Name: ".build-id", Directories: []Directory{{Name: "aa", Files: []FileNode{
				{Name: "1111.debug", Digest: dgBin, IsExecutable: true, HardlinkGroup: "1"},
			}}}},
			{Name: "eager", Files: []FileNode{
				{Name: "a.ninja", Digest: dgNinja, HardlinkGroup: "2"},
				{Name: "b.copy", Digest: dgNinja, HardlinkGroup: "2"},
			}},
			{Name: "exe.unstripped", Files: []FileNode{
				{Name: "foo", Digest: dgBin, IsExecutable: true, HardlinkGroup: "1"},
			}},
		},
	}}
	raw, err := MarshalManifest(Manifest{RBEInstance: "inst", Tree: tree})
	if err != nil {
		t.Fatal(err)
	}
	idx := OpenIndex(IndexOptions{})
	defer idx.Close()
	url := "file://" + filepath.Join(t.TempDir(), "m.pb.zst")
	if _, err := idx.Write(ctx, url, raw); err != nil {
		t.Fatal(err)
	}
	opts := MaterializeOptions{
		DirectDownload: func(rel string, _ FileNode) bool { return strings.HasSuffix(rel, ".ninja") },
		SetXattr:       func(string, string, []byte) error { return nil },
	}

	// Healthy CAS: Materialize overlaps MissingBlobs and links each group.
	healthy := &overlapCAS{blobs: map[Digest][]byte{dgBin: bodyBin, dgNinja: bodyNinja}}
	dest := filepath.Join(t.TempDir(), "out")
	if _, _, _, err := FetchAndMaterializeManifest(ctx, func(context.Context, string) (CASClient, error) { return healthy, nil }, idx, []string{url}, dest, opts); err != nil {
		t.Fatalf("FetchAndMaterializeManifest: %v", err)
	}
	for _, pair := range [][2]string{{".build-id/aa/1111.debug", "exe.unstripped/foo"}, {"eager/a.ninja", "eager/b.copy"}} {
		fi1, err1 := os.Lstat(filepath.Join(dest, pair[0]))
		fi2, err2 := os.Lstat(filepath.Join(dest, pair[1]))
		if err1 != nil || err2 != nil {
			t.Fatalf("Lstat %v: %v, %v", pair, err1, err2)
		}
		if !os.SameFile(fi1, fi2) || fi1.Sys().(*syscall.Stat_t).Nlink != 2 {
			t.Errorf("%s and %s are not one inode with 2 links", pair[0], pair[1])
		}
	}

	// Evicted blob: the canceled Materialize, links included, is rolled back.
	evicted := &overlapCAS{blobs: map[Digest][]byte{dgNinja: bodyNinja}, missing: map[Digest]bool{dgBin: true}}
	destEvicted := filepath.Join(t.TempDir(), "evicted")
	_, _, _, err = FetchAndMaterializeManifest(ctx, func(context.Context, string) (CASClient, error) { return evicted, nil }, idx, []string{url}, destEvicted, opts)
	if !errors.Is(err, ErrNoUsableTree) {
		t.Fatalf("evicted: got err=%v, want ErrNoUsableTree", err)
	}
	if _, statErr := os.Lstat(destEvicted); !os.IsNotExist(statErr) {
		t.Fatalf("evicted destDir still exists: %v", statErr)
	}
}

func TestFetchAndMaterializeManifestSHA256(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bodyA := []byte("manifest A\n")
	bodyB := []byte("manifest B\n")
	dgA, dgB := DigestBytes(bodyA), DigestBytes(bodyB)
	rawA, err := MarshalManifest(Manifest{
		RBEInstance: "inst",
		Tree:        &Tree{Root: Directory{Files: []FileNode{{Name: "a.txt", Digest: dgA}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := MarshalManifest(Manifest{
		RBEInstance: "inst",
		Tree:        &Tree{Root: Directory{Files: []FileNode{{Name: "b.txt", Digest: dgB}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	shaA, shaB := SHA256Hex(rawA), SHA256Hex(rawB)

	cas := &overlapCAS{blobs: map[Digest][]byte{dgA: bodyA, dgB: bodyB}}
	casOpens := 0
	openCAS := func(context.Context, string) (CASClient, error) {
		casOpens++
		return cas, nil
	}
	baseOpts := MaterializeOptions{
		DirectDownload: func(string, FileNode) bool { return true },
		SetXattr:       func(string, string, []byte) error { return nil },
	}

	idxDir := t.TempDir()
	idx := OpenIndex(IndexOptions{})
	defer idx.Close()
	urlA := "file://" + filepath.Join(idxDir, "a.pb.zst")
	urlB := "file://" + filepath.Join(idxDir, "b.pb.zst")
	if _, err := idx.Write(ctx, urlA, rawA); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.Write(ctx, urlB, rawB); err != nil {
		t.Fatal(err)
	}

	// Mismatch on absent destDir skips without opening CAS or creating destDir.
	opts := baseOpts
	opts.ManifestSHA256 = shaB
	destAbsent := filepath.Join(t.TempDir(), "absent")
	_, _, skipped, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA}, destAbsent, opts)
	if !errors.Is(err, ErrNoUsableTree) || !errors.Is(err, ErrManifestSHA256Mismatch) {
		t.Fatalf("mismatch absent destDir: err = %v, want ErrNoUsableTree + ErrManifestSHA256Mismatch", err)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0].Error(), shaA) || !strings.Contains(skipped[0].Error(), shaB) {
		t.Errorf("mismatch skipped = %v, want expected %s and actual %s", skipped, shaB, shaA)
	}
	if casOpens != 0 {
		t.Errorf("casOpens = %d on SHA-256 mismatch, want 0", casOpens)
	}
	if _, statErr := os.Lstat(destAbsent); !os.IsNotExist(statErr) {
		t.Errorf("destAbsent created on SHA-256 mismatch: %v", statErr)
	}

	// Mismatch on non-empty overlay destDir also skips without opening CAS or touching files.
	destOverlay := t.TempDir()
	keepPath := filepath.Join(destOverlay, "keep.txt")
	if err := os.WriteFile(keepPath, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, skipped, err = FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA}, destOverlay, opts)
	if !errors.Is(err, ErrNoUsableTree) || !errors.Is(err, ErrManifestSHA256Mismatch) {
		t.Fatalf("mismatch overlay destDir: err = %v, want ErrNoUsableTree + ErrManifestSHA256Mismatch", err)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0].Error(), shaA) || !strings.Contains(skipped[0].Error(), shaB) {
		t.Errorf("mismatch overlay skipped = %v", skipped)
	}
	if casOpens != 0 {
		t.Errorf("casOpens = %d on overlay SHA-256 mismatch, want 0", casOpens)
	}

	// Matching digest succeeds on both absent and overlay destDir.
	opts.ManifestSHA256 = shaA
	destFresh := filepath.Join(t.TempDir(), "fresh")
	if used, _, skipped, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA}, destFresh, opts); err != nil || used != urlA || len(skipped) != 0 {
		t.Fatalf("match absent destDir = %q, skipped=%v, err=%v", used, skipped, err)
	}
	if got, err := os.ReadFile(filepath.Join(destFresh, "a.txt")); err != nil || string(got) != string(bodyA) {
		t.Fatalf("a.txt = %q, %v", got, err)
	}
	if used, _, skipped, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA}, destOverlay, opts); err != nil || used != urlA || len(skipped) != 0 {
		t.Fatalf("match overlay destDir = %q, skipped=%v, err=%v", used, skipped, err)
	}
	if got, err := os.ReadFile(filepath.Join(destOverlay, "a.txt")); err != nil || string(got) != string(bodyA) {
		t.Fatalf("overlay a.txt = %q, %v", got, err)
	}

	// With multiple URLs in the Go API, a SHA-256 mismatch skips to the next URL.
	opts.ManifestSHA256 = shaB
	destFallback := filepath.Join(t.TempDir(), "fallback")
	if used, _, skipped, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA, urlB}, destFallback, opts); err != nil || used != urlB || len(skipped) != 1 || !errors.Is(skipped[0], ErrManifestSHA256Mismatch) {
		t.Fatalf("fallback on sha mismatch = %q, skipped=%v, err=%v", used, skipped, err)
	}

	// Malformed ManifestSHA256 fails immediately with a non-ErrNoUsableTree error.
	opts.ManifestSHA256 = strings.ToUpper(shaA)
	if _, _, _, err := FetchAndMaterializeManifest(ctx, openCAS, idx, []string{urlA}, filepath.Join(t.TempDir(), "bad"), opts); err == nil || errors.Is(err, ErrNoUsableTree) {
		t.Errorf("malformed ManifestSHA256 err = %v, want non-ErrNoUsableTree error", err)
	}

	// Also verify over gs:// via the in-memory GCS fake.
	gcs := rbetreetest.NewGCS(t)
	gIdx := OpenIndex(IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer gIdx.Close()
	gcsURL := "gs://trees/dev/out/b1/a.pb.zst"
	if _, err := gIdx.Write(ctx, gcsURL, rawA); err != nil {
		t.Fatal(err)
	}
	opts.ManifestSHA256 = shaA
	if used, _, _, err := FetchAndMaterializeManifest(ctx, openCAS, gIdx, []string{gcsURL}, filepath.Join(t.TempDir(), "gcs-ok"), opts); err != nil || used != gcsURL {
		t.Fatalf("gcs match = %q, %v", used, err)
	}
	opts.ManifestSHA256 = shaB
	if _, _, _, err := FetchAndMaterializeManifest(ctx, openCAS, gIdx, []string{gcsURL}, filepath.Join(t.TempDir(), "gcs-bad"), opts); !errors.Is(err, ErrNoUsableTree) || !errors.Is(err, ErrManifestSHA256Mismatch) {
		t.Fatalf("gcs mismatch err = %v, want ErrNoUsableTree + ErrManifestSHA256Mismatch", err)
	}
}
