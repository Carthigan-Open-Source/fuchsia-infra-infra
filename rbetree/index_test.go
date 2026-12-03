// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.fuchsia.dev/infra/rbetree/rbetreetest"
)

func TestValidateKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{
		"a",
		"gi/0123abcd/fuchsia.x64",
		"cipd/fuchsia/third_party/clang/linux-amd64:abcDEF_123-x",
		strings.Repeat("k", maxKeyBytes),
	} {
		if err := ValidateKey(key); err != nil {
			t.Errorf("ValidateKey(%q) = %v, want nil", key, err)
		}
	}
	for _, key := range []string{
		"", "/a", "a/", "a//b", "./a", "a/./b", "a/..", "../a", "a\\b", "a\nb", "a\x00b", "\xff",
		strings.Repeat("k", maxKeyBytes+1),
	} {
		if err := ValidateKey(key); err == nil {
			t.Errorf("ValidateKey(%q) = nil, want error", key)
		}
	}
}

func openIndex(t *testing.T, location string, opts IndexOptions) TreeIndex {
	t.Helper()
	idx, err := OpenIndex(context.Background(), location, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	return idx
}

func TestOpenIndexRejectsBadLocations(t *testing.T) {
	t.Parallel()
	for _, loc := range []string{"", "gs://", "file://host/dir", "file://relative", "s3://bucket", "/abs/dir"} {
		if idx, err := OpenIndex(context.Background(), loc, IndexOptions{NoAuth: true}); err == nil {
			idx.Close()
			t.Errorf("OpenIndex(%q) succeeded, want error", loc)
		}
	}
}

// testIndexRoundTrip publishes, overwrites and looks up keys in idx.
func testIndexRoundTrip(t *testing.T, idx TreeIndex) {
	t.Helper()
	ctx := context.Background()
	key := "gi/0123abcd/fuchsia.x64"
	if _, err := idx.Lookup(ctx, key); !errors.Is(err, ErrNotPublished) {
		t.Fatalf("Lookup before Publish: err = %v, want ErrNotPublished", err)
	}
	e1 := IndexEntry{TreeDigest: DigestBytes([]byte("tree 1")), RBEInstance: "projects/p/instances/a"}
	e2 := IndexEntry{TreeDigest: DigestBytes([]byte("tree 2")), RBEInstance: "projects/p/instances/a"}
	e3 := IndexEntry{TreeDigest: e2.TreeDigest, RBEInstance: "projects/p/instances/b"}
	for _, step := range []struct {
		e, wantPrevious IndexEntry
	}{
		{e1, IndexEntry{}}, // new key
		{e1, e1},           // same entry again: no write
		{e2, e1},           // different tree: replaced
		{e3, e2},           // same tree in a different instance: replaced
	} {
		previous, err := idx.Publish(ctx, key, step.e)
		if err != nil || previous != step.wantPrevious {
			t.Fatalf("Publish(%v) = %v, %v; want previous %v", step.e, previous, err, step.wantPrevious)
		}
		if got, err := idx.Lookup(ctx, key); err != nil || got != step.e {
			t.Fatalf("Lookup = %v, %v; want %v", got, err, step.e)
		}
	}
	if _, err := idx.Publish(ctx, "../escape", e1); err == nil {
		t.Fatal("Publish accepted an invalid key")
	}
	for _, bad := range []IndexEntry{
		{TreeDigest: Digest{Hash: "nope", SizeBytes: 1}, RBEInstance: "projects/p/instances/a"},
		{TreeDigest: e1.TreeDigest},
	} {
		if _, err := idx.Publish(ctx, "k", bad); err == nil {
			t.Fatalf("Publish accepted invalid entry %+v", bad)
		}
	}
}

// testIndexList publishes keys in idx, which must be empty, and in other, whose
// location extends idx's, and checks that idx lists only its own.
func testIndexList(t *testing.T, idx, other TreeIndex) {
	t.Helper()
	ctx := context.Background()
	e := IndexEntry{TreeDigest: DigestBytes([]byte("tree")), RBEInstance: "projects/p/instances/a"}
	for _, key := range []string{"out/r2/fuchsia.x64.json", "out/r1/fuchsia.x64.json", "out/r1/core.x64.json", "out/r10/a.json"} {
		if _, err := idx.Publish(ctx, key, e); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := other.Publish(ctx, "out/r1/other.json", e); err != nil {
		t.Fatal(err)
	}
	for prefix, want := range map[string][]string{
		"out/r1/": {"out/r1/core.x64.json", "out/r1/fuchsia.x64.json"},
		"out/r1":  {"out/r1/core.x64.json", "out/r1/fuchsia.x64.json", "out/r10/a.json"},
		"":        {"out/r1/core.x64.json", "out/r1/fuchsia.x64.json", "out/r10/a.json", "out/r2/fuchsia.x64.json"},
		"out/r3/": nil,
	} {
		got, err := idx.List(ctx, prefix)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("List(%q) = %q, %v; want %q", prefix, got, err, want)
		}
	}
}

func TestFileIndex(t *testing.T) {
	t.Parallel()
	listDir := t.TempDir()
	testIndexList(t, openIndex(t, "file://"+listDir+"/idx", IndexOptions{}), openIndex(t, "file://"+listDir+"/idxx", IndexOptions{}))
	dir := t.TempDir()
	idx := openIndex(t, "file://"+dir, IndexOptions{})
	testIndexRoundTrip(t, idx)
	raw, err := os.ReadFile(filepath.Join(dir, "gi/0123abcd/fuchsia.x64"))
	if want := `{"tree_digest":"` + DigestBytes([]byte("tree 2")).String() + `","rbe_instance":"projects/p/instances/b"}` + "\n"; err != nil || string(raw) != want {
		t.Fatalf("entry file = %q, %v; want %q", raw, err, want)
	}
}

func TestGCSIndex(t *testing.T) {
	t.Parallel()
	gcs := rbetreetest.NewGCS(t)
	idx := openIndex(t, "gs://trees/ci/", IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	if idx.String() != "gs://trees/ci" {
		t.Errorf("String() = %q", idx.String())
	}
	testIndexRoundTrip(t, idx)
	testIndexList(t, openIndex(t, "gs://trees/list", IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true}),
		openIndex(t, "gs://trees/listx", IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true}))
	if _, ok := gcs.Object("trees", "ci/gi/0123abcd/fuchsia.x64"); !ok {
		t.Fatal("entry was not written under the index prefix")
	}
	// A bucket without a prefix names objects by key alone.
	root := openIndex(t, "gs://trees", IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	if _, err := root.Publish(context.Background(), "k", IndexEntry{TreeDigest: DigestBytes(nil), RBEInstance: "projects/p/instances/a"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := gcs.Object("trees", "k"); !ok {
		t.Fatal("entry was not written at the bucket root")
	}
}

func TestFetchTreeByKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const key = "gi/0123abcd/fuchsia.x64"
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

	// The good tree is only in instance b's CAS.
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule cc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	casB, _ := openCAS(ctx, "projects/p/instances/b")
	pushed, err := Push(ctx, casB, src, PushOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// In instance a: a tree whose file blob was never uploaded, and a blob that isn't a tree.
	lost, err := MarshalTree(&Tree{Root: Directory{Files: []FileNode{{Name: "gone", Digest: DigestBytes([]byte("evicted"))}}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	lostDigest, _ := ParseDigest(fakes["projects/p/instances/a"].Put(lost))
	junkDigest, _ := ParseDigest(fakes["projects/p/instances/a"].Put([]byte("not json")))

	entries := []*IndexEntry{
		nil, // not published
		{TreeDigest: junkDigest, RBEInstance: "projects/p/instances/a"},
		{TreeDigest: lostDigest, RBEInstance: "projects/p/instances/a"},
		{TreeDigest: pushed.TreeDigest, RBEInstance: "projects/p/instances/a"}, // wrong instance
		{TreeDigest: pushed.TreeDigest, RBEInstance: "projects/p/instances/b"},
	}
	var indexes []TreeIndex
	for i, e := range entries {
		idx := openIndex(t, "file://"+t.TempDir(), IndexOptions{})
		if e != nil {
			if _, err := idx.Publish(ctx, key, *e); err != nil {
				t.Fatalf("index %d: %v", i, err)
			}
		}
		indexes = append(indexes, idx)
	}

	got, tree, skipped, err := FetchTreeByKey(ctx, openCAS, indexes, key, ValidateOptions{})
	if err != nil || got != *entries[4] {
		t.Fatalf("FetchTreeByKey = %v, %v; want %v", got, err, *entries[4])
	}
	if _, files, _ := tree.Counts(); files != 1 {
		t.Errorf("tree has %d files, want 1", files)
	}
	if len(skipped) != 4 || !errors.Is(skipped[0], ErrNotPublished) ||
		!strings.Contains(skipped[2].Error(), "1 blobs are no longer in CAS") ||
		!strings.Contains(skipped[3].Error(), "in projects/p/instances/a") {
		t.Errorf("skipped = %v", skipped)
	}

	// The first usable index wins, even if a later one also has the key.
	if _, _, skipped, err := FetchTreeByKey(ctx, openCAS, indexes[4:], key, ValidateOptions{}); err != nil || len(skipped) != 0 {
		t.Errorf("FetchTreeByKey(last index) skipped %v, err %v", skipped, err)
	}
	if _, _, _, err := FetchTreeByKey(ctx, openCAS, indexes[:4], key, ValidateOptions{}); !errors.Is(err, ErrNoUsableTree) {
		t.Errorf("FetchTreeByKey(unusable indexes) err = %v", err)
	}
	if _, _, _, err := FetchTreeByKey(ctx, openCAS, indexes, "a//b", ValidateOptions{}); err == nil {
		t.Error("FetchTreeByKey accepted an invalid key")
	}

	// An entry in an instance that can't be opened fails the lookup.
	other := openIndex(t, "file://"+t.TempDir(), IndexOptions{})
	if _, err := other.Publish(ctx, key, IndexEntry{TreeDigest: pushed.TreeDigest, RBEInstance: "projects/p/instances/c"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := FetchTreeByKey(ctx, openCAS, []TreeIndex{other, indexes[4]}, key, ValidateOptions{}); err == nil || !strings.Contains(err.Error(), "unknown instance") {
		t.Errorf("FetchTreeByKey(unopenable instance) err = %v", err)
	}
}
