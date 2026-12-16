// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.fuchsia.dev/infra/rbetree/rbetreetest"
)

func TestValidateURL(t *testing.T) {
	t.Parallel()
	for _, u := range []string{
		"gs://b/o",
		"gs://fuchsia-casfs-tree-index/tbi/out/0123abcd/fuchsia.x64.pb.zst",
		"gs://b/tbi/prebuilt/third_party/clang/linux-x64/abcDEF_123-x.pb.zst",
		"file:///tmp/idx/dev/out/u/a.pb.zst",
		"gs://b/" + strings.Repeat("k", maxObjectNameBytes),
	} {
		if err := ValidateURL(u); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want nil", u, err)
		}
	}
	for _, u := range []string{
		"", "gs://", "gs://b", "gs://b/", "gs:///o", "gs://b/a//b", "gs://b/a/../b", "gs://b/./a", "gs://b/a\\b",
		"gs://b/a%0Ab", "gs://b/o?x=1", "gs://b/o#f", "file://host/x", "file://relative", "file:///", "file:///a/",
		"s3://b/o", "/abs/path", "gs://b/" + strings.Repeat("k", maxObjectNameBytes+1),
	} {
		if err := ValidateURL(u); err == nil {
			t.Errorf("ValidateURL(%q) = nil, want error", u)
		}
	}
	for _, u := range []string{"gs://b", "gs://b/", "gs://b/tbi/out/", "gs://b/tbi/out/r1", "file:///", "file:///tmp/idx/"} {
		if err := ValidatePrefixURL(u); err != nil {
			t.Errorf("ValidatePrefixURL(%q) = %v, want nil", u, err)
		}
	}
	for _, u := range []string{"", "gs://", "gs://b//", "gs://b/a//", "file://relative/", "s3://b/"} {
		if err := ValidatePrefixURL(u); err == nil {
			t.Errorf("ValidatePrefixURL(%q) = nil, want error", u)
		}
	}
}

// testIndex writes, rewrites, reads and lists manifests under base, a URL
// prefix ending in "/".
func testIndex(t *testing.T, x *Index, base string) {
	t.Helper()
	ctx := context.Background()
	u := base + "tbi/out/r1/fuchsia.x64.pb.zst"
	if _, err := x.Read(ctx, u); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("Read before Write: err = %v, want ErrNotPublished", err)
	}
	for _, step := range []struct {
		data         string
		wantReplaced bool
	}{
		{"one", false}, // new
		{"one", false}, // same contents again: no write
		{"two", true},  // different contents: replaced
	} {
		replaced, err := x.Write(ctx, u, []byte(step.data))
		if err != nil || replaced != step.wantReplaced {
			t.Fatalf("Write(%q) = %v, %v; want replaced %v", step.data, replaced, err, step.wantReplaced)
		}
		if got, err := x.Read(ctx, u); err != nil || string(got) != step.data {
			t.Fatalf("Read = %q, %v; want %q", got, err, step.data)
		}
	}
	if _, err := x.Write(ctx, base+"a/../escape", []byte("x")); err == nil {
		t.Fatal("Write accepted an invalid URL")
	}
	for _, name := range []string{"tbi/out/r1/core.x64.pb.zst", "tbi/out/r10/a.pb.zst", "tbi/out/r2/fuchsia.x64.pb.zst", "tbi/outx/r1/b.pb.zst"} {
		if _, err := x.Write(ctx, base+name, []byte("m")); err != nil {
			t.Fatal(err)
		}
	}
	for prefix, want := range map[string][]string{
		"tbi/out/r1/": {"tbi/out/r1/core.x64.pb.zst", "tbi/out/r1/fuchsia.x64.pb.zst"},
		"tbi/out/r1":  {"tbi/out/r1/core.x64.pb.zst", "tbi/out/r1/fuchsia.x64.pb.zst", "tbi/out/r10/a.pb.zst"},
		"tbi/out/":    {"tbi/out/r1/core.x64.pb.zst", "tbi/out/r1/fuchsia.x64.pb.zst", "tbi/out/r10/a.pb.zst", "tbi/out/r2/fuchsia.x64.pb.zst"},
		"tbi/out/r3/": nil,
		"nothing/":    nil,
	} {
		var wantURLs []string
		for _, w := range want {
			wantURLs = append(wantURLs, base+w)
		}
		got, err := x.List(ctx, base+prefix)
		if err != nil || !slices.Equal(got, wantURLs) {
			t.Errorf("List(%q) = %q, %v; want %q", base+prefix, got, err, wantURLs)
		}
	}
}

func TestFileIndex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	x := OpenIndex(IndexOptions{})
	defer x.Close()
	testIndex(t, x, "file://"+dir+"/")
	if raw, err := os.ReadFile(filepath.Join(dir, "tbi/out/r1/fuchsia.x64.pb.zst")); err != nil || string(raw) != "two" {
		t.Fatalf("manifest file = %q, %v", raw, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "tbi/out/r1")); len(entries) != 2 {
		t.Errorf("tbi/out/r1 has %d entries, want 2 (no leftover temporary files)", len(entries))
	}
}

func TestGCSIndex(t *testing.T) {
	t.Parallel()
	gcs := rbetreetest.NewGCS(t)
	x := OpenIndex(IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer x.Close()
	testIndex(t, x, "gs://trees/")
	if got, ok := gcs.Object("trees", "tbi/out/r1/fuchsia.x64.pb.zst"); !ok || string(got) != "two" {
		t.Fatalf("object = %q, %v", got, ok)
	}
	// A prefix at the bucket root lists every object.
	if got, err := x.List(context.Background(), "gs://trees"); err != nil || len(got) != 5 {
		t.Errorf("List(gs://trees) = %q, %v; want 5 URLs", got, err)
	}
}

func TestFetchManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Two RBE instances, each with its own CAS.
	fakes := map[string]*rbetreetest.CAS{
		"projects/p/instances/a": rbetreetest.NewCAS(t, false),
		"projects/p/instances/b": rbetreetest.NewCAS(t, false),
	}
	clients := map[string]CASClient{}
	openCAS := func(_ context.Context, instance string) (CASClient, error) {
		if c, ok := clients[instance]; ok {
			return c, nil
		}
		fake, ok := fakes[instance]
		if !ok {
			return nil, errors.New("unknown instance " + instance)
		}
		clients[instance] = newTestClient(t, fake)
		return clients[instance], nil
	}

	// The good tree's blobs are only in instance b's CAS.
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule cc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	casB, _ := openCAS(ctx, "projects/p/instances/b")
	pushed, err := Push(ctx, casB, src, PushOptions{RBEInstance: "projects/p/instances/b"})
	if err != nil {
		t.Fatal(err)
	}
	wrongInstance, err := MarshalManifest(Manifest{RBEInstance: "projects/p/instances/a", Tree: pushed.Tree})
	if err != nil {
		t.Fatal(err)
	}
	lost, err := MarshalManifest(Manifest{RBEInstance: "projects/p/instances/a", Tree: &Tree{Root: Directory{
		Files: []FileNode{{Name: "gone", Digest: DigestBytes([]byte("evicted"))}},
	}}})
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	x := OpenIndex(IndexOptions{})
	defer x.Close()
	manifests := [][]byte{
		nil, // not published
		[]byte("not a manifest"),
		lost,
		wrongInstance,
		pushed.Manifest,
	}
	var urls []string
	for i, m := range manifests {
		u := "file://" + filepath.Join(dir, string(rune('a'+i)), "out.pb.zst")
		if m != nil {
			if _, err := x.Write(ctx, u, m); err != nil {
				t.Fatal(err)
			}
		}
		urls = append(urls, u)
	}

	used, m, skipped, err := FetchManifest(ctx, openCAS, x, urls, ValidateOptions{})
	if err != nil || used != urls[4] || m.RBEInstance != "projects/p/instances/b" {
		t.Fatalf("FetchManifest = %q, %q, %v; want %q in instance b", used, m.RBEInstance, err, urls[4])
	}
	if _, files, _ := m.Tree.Counts(); files != 1 {
		t.Errorf("tree has %d files, want 1", files)
	}
	if len(skipped) != 4 || !errors.Is(skipped[0], ErrNotPublished) ||
		!strings.Contains(skipped[1].Error(), "not zstd-compressed") ||
		!strings.Contains(skipped[2].Error(), "1 blobs are no longer in CAS of projects/p/instances/a") ||
		!strings.Contains(skipped[3].Error(), "1 blobs are no longer in CAS of projects/p/instances/a") {
		t.Errorf("skipped = %v", skipped)
	}

	// The first usable URL wins, even if a later one also has a usable tree.
	if used, _, skipped, err := FetchManifest(ctx, openCAS, x, []string{urls[4], urls[4]}, ValidateOptions{}); err != nil || used != urls[4] || len(skipped) != 0 {
		t.Errorf("FetchManifest(good first) = %q, skipped %v, err %v", used, skipped, err)
	}
	if _, _, _, err := FetchManifest(ctx, openCAS, x, urls[:4], ValidateOptions{}); !errors.Is(err, ErrNoUsableTree) {
		t.Errorf("FetchManifest(unusable URLs) err = %v", err)
	}
	if _, _, _, err := FetchManifest(ctx, openCAS, x, []string{"file://relative"}, ValidateOptions{}); err == nil || errors.Is(err, ErrNoUsableTree) {
		t.Errorf("FetchManifest(invalid URL) err = %v, want a non-exit-3 error", err)
	}

	// A manifest in an instance that can't be opened fails the fetch.
	other, err := MarshalManifest(Manifest{RBEInstance: "projects/p/instances/c", Tree: pushed.Tree})
	if err != nil {
		t.Fatal(err)
	}
	otherURL := "file://" + filepath.Join(dir, "other.pb.zst")
	if _, err := x.Write(ctx, otherURL, other); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := FetchManifest(ctx, openCAS, x, []string{otherURL, urls[4]}, ValidateOptions{}); err == nil || !strings.Contains(err.Error(), "unknown instance") {
		t.Errorf("FetchManifest(unopenable instance) err = %v", err)
	}
}

// testCreate checks Index.Create's create-only semantics at u.
func testCreate(t *testing.T, x *Index, u string) {
	t.Helper()
	ctx := context.Background()
	if created, err := x.Create(ctx, u, []byte("one")); err != nil || !created {
		t.Fatalf("Create(new) = %v, %v; want created", created, err)
	}
	if created, err := x.Create(ctx, u, []byte("one")); err != nil || created {
		t.Fatalf("Create(same bytes) = %v, %v; want a no-op", created, err)
	}
	if _, err := x.Create(ctx, u, []byte("two")); !errors.Is(err, ErrExists) {
		t.Fatalf("Create(different bytes) err = %v, want ErrExists", err)
	}
	if got, err := x.Read(ctx, u); err != nil || string(got) != "one" {
		t.Fatalf("Read after Create = %q, %v; want the first bytes", got, err)
	}
	if _, err := x.Create(ctx, u+"/../x", []byte("one")); err == nil {
		t.Fatal("Create accepted an invalid URL")
	}
}

func TestIndexCreate(t *testing.T) {
	t.Parallel()
	x := OpenIndex(IndexOptions{})
	defer x.Close()
	dir := t.TempDir()
	testCreate(t, x, "file://"+dir+"/tbi/out/r1/a.pb.zst")
	if entries, _ := os.ReadDir(filepath.Join(dir, "tbi/out/r1")); len(entries) != 1 {
		t.Errorf("tbi/out/r1 has %d entries, want 1 (no leftover temporary files)", len(entries))
	}

	gcs := rbetreetest.NewGCS(t)
	g := OpenIndex(IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer g.Close()
	testCreate(t, g, "gs://trees/tbi/out/r1/a.pb.zst")
}

func testReadLimit(t *testing.T, x *Index, base string) {
	t.Helper()
	ctx := context.Background()

	if _, err := x.ReadLimit(ctx, base+"missing.json", 1024); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("ReadLimit(missing) err = %v, want ErrNotPublished", err)
	}
	if _, err := x.ReadLimit(ctx, base+"a.json", -1); err == nil {
		t.Fatal("ReadLimit(negative maxBytes) succeeded, want error")
	}

	// Empty object succeeds even at limit 0.
	emptyURL := base + "empty.bin"
	if _, err := x.Write(ctx, emptyURL, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := x.ReadLimit(ctx, emptyURL, 0); err != nil || len(got) != 0 {
		t.Fatalf("ReadLimit(empty, 0) = %q, %v; want empty", got, err)
	}

	// Binary bytes round-trip verbatim.
	bin := []byte{0x00, 0x01, 0xfe, 0xff, '\n', 'x'}
	binURL := base + "bin.dat"
	if _, err := x.Write(ctx, binURL, bin); err != nil {
		t.Fatal(err)
	}
	if got, err := x.ReadLimit(ctx, binURL, int64(len(bin))); err != nil || !bytes.Equal(got, bin) {
		t.Fatalf("ReadLimit(bin, exact) = %x, %v; want %x", got, err, bin)
	}
	if _, err := x.ReadLimit(ctx, binURL, int64(len(bin)-1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadLimit(bin, len-1) err = %v, want ErrTooLarge", err)
	}

	// 1 MiB boundary.
	const limit = 1 << 20
	exactURL := base + "exact1m.bin"
	exact := bytes.Repeat([]byte("a"), limit)
	if _, err := x.Write(ctx, exactURL, exact); err != nil {
		t.Fatal(err)
	}
	if got, err := x.ReadLimit(ctx, exactURL, limit); err != nil || !bytes.Equal(got, exact) {
		t.Fatalf("ReadLimit(1 MiB, 1 MiB) len=%d err=%v", len(got), err)
	}
	overURL := base + "over1m.bin"
	over := bytes.Repeat([]byte("b"), limit+1)
	if _, err := x.Write(ctx, overURL, over); err != nil {
		t.Fatal(err)
	}
	if _, err := x.ReadLimit(ctx, overURL, limit); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadLimit(1 MiB+1, 1 MiB) err = %v, want ErrTooLarge", err)
	}
}

func TestIndexReadLimit(t *testing.T) {
	t.Parallel()
	x := OpenIndex(IndexOptions{})
	defer x.Close()
	testReadLimit(t, x, "file://"+t.TempDir()+"/")

	gcs := rbetreetest.NewGCS(t)
	g := OpenIndex(IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer g.Close()
	testReadLimit(t, g, "gs://trees/")
}
