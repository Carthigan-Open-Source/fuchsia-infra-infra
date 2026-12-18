// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"github.com/klauspost/compress/zstd"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"go.fuchsia.dev/infra/rbetree/rbetreepb"
)

// maxManifestBytes caps the decompressed size of a manifest (256 MiB). The
// manifest of a fuchsia.x64 out/ directory is a few MiB.
const maxManifestBytes = 256 << 20

// MaxMetadataBytes caps the encoded size of a manifest's metadata block (1 MiB).
const MaxMetadataBytes = 1 << 20

// Manifest is what a manifest URL holds: a tree, the RBE instance whose CAS
// holds the tree's files, and optional producer-defined JSON metadata. Its
// encoding (MarshalManifest) is a zstd-compressed rbetreepb.RBETree, which
// records the tree as a standard REAPI v2 Tree.
type Manifest struct {
	RBEInstance string         `json:"rbe_instance"`
	Tree        *Tree          `json:"tree"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

var deterministic = proto.MarshalOptions{Deterministic: true}

// MarshalManifest validates m and encodes it as a zstd-compressed
// rbetreepb.RBETree. The encoding is deterministic, so equal manifests encode
// to equal bytes.
func MarshalManifest(m Manifest) ([]byte, error) {
	if m.RBEInstance == "" {
		return nil, errors.New("manifest has no RBE instance")
	}
	if err := m.Tree.ValidateWithOptions(ValidateOptions{AllowExternalSymlinks: true}); err != nil {
		return nil, err
	}
	tree, _, err := treeProto(m.Tree)
	if err != nil {
		return nil, err
	}
	msg := &rbetreepb.RBETree{RbeInstance: m.RBEInstance, Tree: tree}
	if r := m.Tree.Relocation; r != nil {
		msg.Relocation = &rbetreepb.Relocation{Vars: r.Vars, Files: r.Files}
	}
	if len(m.Metadata) > 0 {
		md, err := structpb.NewStruct(m.Metadata)
		if err != nil {
			return nil, fmt.Errorf("invalid manifest metadata: %w", err)
		}
		if size := proto.Size(md); size > MaxMetadataBytes {
			return nil, fmt.Errorf("manifest metadata is %d bytes, exceeds limit of %d bytes", size, MaxMetadataBytes)
		}
		msg.Metadata = md
	}
	raw, err := deterministic.Marshal(msg)
	if err != nil {
		return nil, err
	}
	enc, err := getZstdEncoder()
	if err != nil {
		return nil, err
	}
	return enc.EncodeAll(raw, make([]byte, 0, len(raw)/4)), nil
}

// UnmarshalManifest decodes a manifest written by MarshalManifest and validates
// its tree with opts.
func UnmarshalManifest(data []byte, opts ValidateOptions) (Manifest, error) {
	msg, err := DecodeManifestProto(data)
	if err != nil {
		return Manifest{}, err
	}
	if msg.GetRbeInstance() == "" {
		return Manifest{}, errors.New("invalid manifest: no RBE instance")
	}
	root, err := directoryFromProto(msg.GetTree())
	if err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest: %w", err)
	}
	t := &Tree{Root: root}
	if r := msg.GetRelocation(); r != nil {
		t.Relocation = &Relocation{Vars: r.GetVars(), Files: r.GetFiles()}
		if t.Relocation.Vars == nil {
			t.Relocation.Vars = map[string]string{}
		}
	}
	if err := t.ValidateWithOptions(opts); err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest: %w", err)
	}
	var metadata map[string]any
	if md := msg.GetMetadata(); md != nil && len(md.GetFields()) > 0 {
		metadata = md.AsMap()
	}
	return Manifest{RBEInstance: msg.GetRbeInstance(), Tree: t, Metadata: metadata}, nil
}

// DecodeManifestProto decompresses and parses an encoded manifest without
// validating it.
func DecodeManifestProto(data []byte) (*rbetreepb.RBETree, error) {
	if len(data) < 4 || [4]byte(data[:4]) != zstdMagic {
		return nil, errors.New("invalid manifest: not zstd-compressed")
	}
	dec, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderMaxMemory(maxManifestBytes))
	if err != nil {
		return nil, err
	}
	defer dec.Close()
	raw, err := io.ReadAll(io.LimitReader(dec, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("invalid manifest: decompressing: %w", err)
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("invalid manifest: more than %d bytes decompressed", maxManifestBytes)
	}
	msg := &rbetreepb.RBETree{}
	if err := proto.Unmarshal(raw, msg); err != nil {
		return nil, fmt.Errorf("invalid manifest: %w", err)
	}
	return msg, nil
}

// SHA256Hex returns the lowercase hex SHA-256 of data, the form in which
// producers report the manifests they write.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ValidateSHA256Hex checks that s is a 64-character lowercase hex SHA-256 digest.
func ValidateSHA256Hex(s string) error {
	if len(s) != 64 || strings.Trim(s, "0123456789abcdef") != "" {
		return fmt.Errorf("invalid SHA-256 %q: want 64 lowercase hex characters", s)
	}
	return nil
}

func reDigest(d Digest) *repb.Digest { return &repb.Digest{Hash: d.Hash, SizeBytes: d.SizeBytes} }

// treeProto converts t to a REAPI Tree. Entries are sorted by name, as REAPI
// requires, and children are listed once per distinct digest, in the order a
// depth-first walk first reaches them. It also returns the digest of the root
// Directory.
func treeProto(t *Tree) (*repb.Tree, Digest, error) {
	out := &repb.Tree{}
	seen := map[Digest]bool{}
	var convert func(d Directory) (*repb.Directory, Digest, error)
	convert = func(d Directory) (*repb.Directory, Digest, error) {
		pd := &repb.Directory{}
		for _, f := range d.Files {
			fn := &repb.FileNode{Name: f.Name, Digest: reDigest(f.Digest), IsExecutable: f.IsExecutable}
			if f.HardlinkGroup != "" {
				fn.NodeProperties = &repb.NodeProperties{
					Properties: []*repb.NodeProperty{{Name: HardlinkGroupProperty, Value: f.HardlinkGroup}},
				}
			}
			pd.Files = append(pd.Files, fn)
		}
		for _, s := range d.Symlinks {
			pd.Symlinks = append(pd.Symlinks, &repb.SymlinkNode{Name: s.Name, Target: s.Target})
		}
		for _, sub := range d.Directories {
			child, digest, err := convert(sub)
			if err != nil {
				return nil, Digest{}, err
			}
			pd.Directories = append(pd.Directories, &repb.DirectoryNode{Name: sub.Name, Digest: reDigest(digest)})
			if !seen[digest] {
				seen[digest] = true
				out.Children = append(out.Children, child)
			}
		}
		slices.SortFunc(pd.Files, func(a, b *repb.FileNode) int { return cmp.Compare(a.Name, b.Name) })
		slices.SortFunc(pd.Symlinks, func(a, b *repb.SymlinkNode) int { return cmp.Compare(a.Name, b.Name) })
		slices.SortFunc(pd.Directories, func(a, b *repb.DirectoryNode) int { return cmp.Compare(a.Name, b.Name) })
		raw, err := deterministic.Marshal(pd)
		if err != nil {
			return nil, Digest{}, err
		}
		return pd, DigestBytes(raw), nil
	}
	root, rootDigest, err := convert(t.Root)
	if err != nil {
		return nil, Digest{}, err
	}
	out.Root = root
	return out, rootDigest, nil
}

// RootDigest returns the REAPI digest of t's root Directory, which identifies
// the tree's contents independently of its manifest's RBE instance and
// relocation block.
func RootDigest(t *Tree) (Digest, error) {
	_, d, err := treeProto(t)
	return d, err
}

func digestFromProto(d *repb.Digest) (Digest, error) {
	if d == nil {
		return Digest{}, errors.New("missing digest")
	}
	out := Digest{Hash: d.GetHash(), SizeBytes: d.GetSizeBytes()}
	return out, out.Validate()
}

// directoryFromProto rebuilds the nested root Directory of a REAPI Tree. Each
// DirectoryNode must name a child of the Tree whose encoding has that digest.
func directoryFromProto(t *repb.Tree) (Directory, error) {
	if t.GetRoot() == nil {
		return Directory{}, errors.New("tree has no root directory")
	}
	children := make(map[Digest]*repb.Directory, len(t.GetChildren()))
	for _, c := range t.GetChildren() {
		raw, err := deterministic.Marshal(c)
		if err != nil {
			return Directory{}, err
		}
		children[DigestBytes(raw)] = c
	}
	var convert func(pd *repb.Directory, name string) (Directory, error)
	convert = func(pd *repb.Directory, name string) (Directory, error) {
		d := Directory{Name: name}
		for _, f := range pd.GetFiles() {
			digest, err := digestFromProto(f.GetDigest())
			if err != nil {
				return Directory{}, fmt.Errorf("file %q: %w", f.GetName(), err)
			}
			var hlGroup string
			for _, prop := range f.GetNodeProperties().GetProperties() {
				if prop.GetName() == HardlinkGroupProperty {
					if prop.GetValue() == "" {
						return Directory{}, fmt.Errorf("file %q: empty %s property", f.GetName(), HardlinkGroupProperty)
					}
					if hlGroup != "" && hlGroup != prop.GetValue() {
						return Directory{}, fmt.Errorf("file %q: conflicting %s properties %q and %q", f.GetName(), HardlinkGroupProperty, hlGroup, prop.GetValue())
					}
					hlGroup = prop.GetValue()
				}
			}
			d.Files = append(d.Files, FileNode{Name: f.GetName(), Digest: digest, IsExecutable: f.GetIsExecutable(), HardlinkGroup: hlGroup})
		}
		for _, s := range pd.GetSymlinks() {
			d.Symlinks = append(d.Symlinks, SymlinkNode{Name: s.GetName(), Target: s.GetTarget()})
		}
		for _, n := range pd.GetDirectories() {
			digest, err := digestFromProto(n.GetDigest())
			if err != nil {
				return Directory{}, fmt.Errorf("directory %q: %w", n.GetName(), err)
			}
			child, ok := children[digest]
			if !ok {
				return Directory{}, fmt.Errorf("directory %q: digest %s is not among the tree's children", n.GetName(), digest)
			}
			sub, err := convert(child, n.GetName())
			if err != nil {
				return Directory{}, err
			}
			d.Directories = append(d.Directories, sub)
		}
		return d, nil
	}
	return convert(t.GetRoot(), "")
}
