// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/proto"

	"go.fuchsia.dev/infra/rbetree/rbetreepb"
)

func testTree() *Tree {
	shared := Directory{Files: []FileNode{{Name: "shared.ninja", Digest: DigestBytes([]byte("build x: phony\n"))}}}
	tcA, tcB := shared, shared
	tcA.Name, tcB.Name = "tc_a", "tc_b"
	return &Tree{
		Root: Directory{
			Files: []FileNode{
				{Name: "args.gn", Digest: DigestBytes([]byte("is_debug = false\n"))},
				{Name: "tool", Digest: DigestBytes([]byte("#!/bin/sh\n")), IsExecutable: true},
			},
			Directories: []Directory{
				{Name: "empty"},
				{Name: "lib", Symlinks: []SymlinkNode{{Name: "tool-link", Target: "../tool"}}},
				tcA, tcB,
			},
			Symlinks: []SymlinkNode{{Name: "src", Target: "/producer/fuchsia/src"}},
		},
		Relocation: &Relocation{Vars: map[string]string{"FUCHSIA_DIR": "/producer/fuchsia"}, Files: []string{"args.gn"}},
	}
}

// TestManifestRoundTrip round-trips a tree whose entries are sorted by name, as
// BuildTree's are. (Encoding sorts them.)
func TestManifestRoundTrip(t *testing.T) {
	t.Parallel()
	tree := testTree()
	m := Manifest{RBEInstance: "projects/rbe-fuchsia-prod/instances/default", Tree: tree}
	raw, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, zstdMagic[:]) {
		t.Fatalf("manifest is not zstd-compressed: %x", raw[:4])
	}
	again, err := MarshalManifest(m)
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("MarshalManifest is not deterministic (err %v)", err)
	}
	got, err := UnmarshalManifest(raw, ValidateOptions{AllowExternalSymlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(m, got); diff != "" {
		t.Fatalf("round-trip diff (-want +got):\n%s", diff)
	}
	// The tree has an absolute symlink, so default validation rejects it.
	if _, err := UnmarshalManifest(raw, ValidateOptions{}); err == nil {
		t.Error("UnmarshalManifest accepted an external symlink without AllowExternalSymlinks")
	}
}

// TestManifestIsREAPITree pins the wire format to the RBETree message: a REAPI Tree
// whose directories are referenced by the digests of their encodings.
func TestManifestIsREAPITree(t *testing.T) {
	t.Parallel()
	raw, err := MarshalManifest(Manifest{RBEInstance: "projects/p/instances/i", Tree: testTree()})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := DecodeManifestProto(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.GetRbeInstance() != "projects/p/instances/i" || msg.GetRelocation().GetVars()["FUCHSIA_DIR"] != "/producer/fuchsia" {
		t.Fatalf("RBETree = %v", msg)
	}
	root := msg.GetTree().GetRoot()
	var names []string
	for _, d := range root.GetDirectories() {
		names = append(names, d.GetName())
	}
	if want := "empty lib tc_a tc_b"; strings.Join(names, " ") != want {
		t.Errorf("root directories = %v, want sorted %q", names, want)
	}
	// tc_a and tc_b have the same contents, so they share one child.
	if got := len(msg.GetTree().GetChildren()); got != 3 {
		t.Errorf("tree has %d children, want 3 (empty, lib, one shared tc)", got)
	}
	for _, d := range root.GetDirectories() {
		found := false
		for _, c := range msg.GetTree().GetChildren() {
			b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
			if DigestBytes(b).Hash == d.GetDigest().GetHash() {
				found = true
			}
		}
		if !found {
			t.Errorf("directory %q: no child with digest %s", d.GetName(), d.GetDigest().GetHash())
		}
	}
	rootRaw, _ := proto.MarshalOptions{Deterministic: true}.Marshal(root)
	if got, err := RootDigest(testTree()); err != nil || got != DigestBytes(rootRaw) {
		t.Errorf("RootDigest = %v, %v; want %v", got, err, DigestBytes(rootRaw))
	}
}

func TestUnmarshalManifestRejects(t *testing.T) {
	t.Parallel()
	encode := func(msg *rbetreepb.RBETree) []byte {
		raw, err := proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		enc, _ := getZstdEncoder()
		return enc.EncodeAll(raw, nil)
	}
	good := DigestBytes([]byte("x"))
	reGood := &repb.Digest{Hash: good.Hash, SizeBytes: good.SizeBytes}
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"plain protobuf": {[]byte("\x0a\x01x"), "not zstd-compressed"},
		"not protobuf":   {func() []byte { enc, _ := getZstdEncoder(); return enc.EncodeAll([]byte("\xff\xff\xff"), nil) }(), "invalid manifest"},
		"no instance":    {encode(&rbetreepb.RBETree{Tree: &repb.Tree{Root: &repb.Directory{}}}), "no RBE instance"},
		"no root":        {encode(&rbetreepb.RBETree{RbeInstance: "i", Tree: &repb.Tree{}}), "no root directory"},
		"missing child": {encode(&rbetreepb.RBETree{RbeInstance: "i", Tree: &repb.Tree{Root: &repb.Directory{
			Directories: []*repb.DirectoryNode{{Name: "d", Digest: reGood}},
		}}}), "not among the tree's children"},
		"bad file digest": {encode(&rbetreepb.RBETree{RbeInstance: "i", Tree: &repb.Tree{Root: &repb.Directory{
			Files: []*repb.FileNode{{Name: "f", Digest: &repb.Digest{Hash: "nope"}}},
		}}}), "invalid digest hash"},
		"duplicate name": {encode(&rbetreepb.RBETree{RbeInstance: "i", Tree: &repb.Tree{Root: &repb.Directory{
			Files: []*repb.FileNode{{Name: "f", Digest: reGood}, {Name: "f", Digest: reGood}},
		}}}), "f"},
		"relocation file not in tree": {encode(&rbetreepb.RBETree{RbeInstance: "i", Tree: &repb.Tree{Root: &repb.Directory{}},
			Relocation: &rbetreepb.Relocation{Vars: map[string]string{"A": "/a"}, Files: []string{"missing"}}}), "missing"},
	} {
		if _, err := UnmarshalManifest(tc.data, ValidateOptions{}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: UnmarshalManifest err = %v, want %q", name, err, tc.want)
		}
	}
	if _, err := MarshalManifest(Manifest{Tree: testTree()}); err == nil {
		t.Error("MarshalManifest accepted a manifest without an RBE instance")
	}
}

func TestManifestCompresses(t *testing.T) {
	t.Parallel()
	var dirs []Directory
	for i := range 40 {
		var files []FileNode
		for j := range 25 {
			files = append(files, FileNode{Name: fmt.Sprintf("obj_%02d.o", j), Digest: DigestBytes(fmt.Appendf(nil, "%d-%d", i, j))})
		}
		dirs = append(dirs, Directory{Name: fmt.Sprintf("dir_%02d", i), Files: files})
	}
	tree := &Tree{Root: Directory{Directories: dirs}}
	raw, err := MarshalManifest(Manifest{RBEInstance: "i", Tree: tree})
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalManifest(raw, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(tree, got.Tree); diff != "" {
		t.Fatalf("round-trip diff (-want +got):\n%s", diff)
	}
	// 1000 file nodes, each with a 64-character hash, compress to well under their
	// hex size because the hashes are stored once each and names repeat.
	if len(raw) > 1000*64 {
		t.Errorf("manifest is %d bytes, want at most %d", len(raw), 1000*64)
	}
}

func TestManifestHardlinkGroupRoundTrip(t *testing.T) {
	t.Parallel()
	d := DigestBytes([]byte("\x7fELFdebug"))
	tree := &Tree{Root: Directory{
		Directories: []Directory{
			{Name: ".build-id", Directories: []Directory{{Name: "aa", Files: []FileNode{
				{Name: "1111.debug", Digest: d, IsExecutable: true, HardlinkGroup: "1"},
			}}}},
			{Name: "exe.unstripped", Files: []FileNode{
				{Name: "foo", Digest: d, IsExecutable: true, HardlinkGroup: "1"},
			}},
		},
	}}
	m := Manifest{RBEInstance: "projects/p/instances/i", Tree: tree}
	raw, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := DecodeManifestProto(raw)
	if err != nil {
		t.Fatal(err)
	}
	foundProp := 0
	for _, dir := range msg.GetTree().GetChildren() {
		for _, f := range dir.GetFiles() {
			for _, p := range f.GetNodeProperties().GetProperties() {
				if p.GetName() == HardlinkGroupProperty && p.GetValue() == "1" {
					foundProp++
				}
			}
		}
	}
	if foundProp != 2 {
		t.Fatalf("proto hardlink_group properties = %d, want 2", foundProp)
	}
	got, err := UnmarshalManifest(raw, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(m, got); diff != "" {
		t.Fatalf("round-trip diff (-want +got):\n%s", diff)
	}

	// Reject empty or conflicting hardlink_group node properties.
	encode := func(props []*repb.NodeProperty) []byte {
		pb := &rbetreepb.RBETree{
			RbeInstance: "i",
			Tree: &repb.Tree{Root: &repb.Directory{Files: []*repb.FileNode{{
				Name:           "a",
				Digest:         reDigest(d),
				NodeProperties: &repb.NodeProperties{Properties: props},
			}}}},
		}
		b, err := proto.Marshal(pb)
		if err != nil {
			t.Fatal(err)
		}
		enc, _ := getZstdEncoder()
		return enc.EncodeAll(b, nil)
	}
	if _, err := UnmarshalManifest(encode([]*repb.NodeProperty{{Name: HardlinkGroupProperty, Value: ""}}), ValidateOptions{}); err == nil {
		t.Error("UnmarshalManifest accepted empty hardlink_group")
	}
	if _, err := UnmarshalManifest(encode([]*repb.NodeProperty{
		{Name: HardlinkGroupProperty, Value: "1"},
		{Name: HardlinkGroupProperty, Value: "2"},
	}), ValidateOptions{}); err == nil {
		t.Error("UnmarshalManifest accepted conflicting hardlink_group properties")
	}
}

func TestManifestMetadataRoundTrip(t *testing.T) {
	t.Parallel()
	meta := map[string]any{
		"schema_version": float64(1),
		"args_gn":        "is_debug = false\n",
		"enabled":        true,
		"optional":       nil,
		"tags":           []any{"x64", "eng"},
		"nested": map[string]any{
			"k2": "v2",
			"k1": "v1",
		},
	}
	m := Manifest{RBEInstance: "projects/p/instances/i", Tree: testTree(), Metadata: meta}
	raw, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	again, err := MarshalManifest(m)
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("MarshalManifest with metadata is not deterministic (err %v)", err)
	}
	got, err := UnmarshalManifest(raw, ValidateOptions{AllowExternalSymlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(m, got); diff != "" {
		t.Fatalf("round-trip diff (-want +got):\n%s", diff)
	}

	// Changing metadata changes the manifest SHA-256 while leaving RootDigest unchanged.
	m2 := Manifest{RBEInstance: m.RBEInstance, Tree: testTree(), Metadata: map[string]any{"schema_version": float64(2)}}
	raw2, err := MarshalManifest(m2)
	if err != nil {
		t.Fatal(err)
	}
	if SHA256Hex(raw) == SHA256Hex(raw2) {
		t.Error("different metadata produced identical manifest SHA-256")
	}

	// Empty map encodes identically to nil metadata (omitted from proto).
	rawNil, err := MarshalManifest(Manifest{RBEInstance: "i", Tree: testTree()})
	if err != nil {
		t.Fatal(err)
	}
	rawEmpty, err := MarshalManifest(Manifest{RBEInstance: "i", Tree: testTree(), Metadata: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawNil, rawEmpty) {
		t.Error("empty Metadata map did not encode identically to nil Metadata")
	}
	msg, err := DecodeManifestProto(rawEmpty)
	if err != nil {
		t.Fatal(err)
	}
	if msg.GetMetadata() != nil {
		t.Errorf("empty Metadata map populated proto Metadata: %v", msg.GetMetadata())
	}

	// Reject unsupported value types.
	if _, err := MarshalManifest(Manifest{
		RBEInstance: "i",
		Tree:        testTree(),
		Metadata:    map[string]any{"bad": make(chan int)},
	}); err == nil || !strings.Contains(err.Error(), "invalid manifest metadata") {
		t.Errorf("MarshalManifest(chan) err = %v, want invalid manifest metadata", err)
	}

	// Reject metadata exceeding MaxMetadataBytes.
	oversize := strings.Repeat("a", MaxMetadataBytes+1)
	if _, err := MarshalManifest(Manifest{
		RBEInstance: "i",
		Tree:        testTree(),
		Metadata:    map[string]any{"blob": oversize},
	}); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Errorf("MarshalManifest(oversize) err = %v, want exceeds limit", err)
	}
}

func TestValidateSHA256Hex(t *testing.T) {
	t.Parallel()
	good := SHA256Hex([]byte("hello"))
	if err := ValidateSHA256Hex(good); err != nil {
		t.Errorf("ValidateSHA256Hex(%q) = %v, want nil", good, err)
	}
	for _, bad := range []string{
		"",
		good[:63],
		good + "0",
		strings.ToUpper(good),
		strings.Repeat("g", 64),
		" " + good[:63],
	} {
		if err := ValidateSHA256Hex(bad); err == nil {
			t.Errorf("ValidateSHA256Hex(%q) = nil, want error", bad)
		}
	}
}
