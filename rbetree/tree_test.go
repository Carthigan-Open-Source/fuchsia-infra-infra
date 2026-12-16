// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestValidate(t *testing.T) {
	t.Parallel()
	d := DigestBytes(nil)
	syms := func(s ...SymlinkNode) *Tree { return &Tree{Root: Directory{Symlinks: s}} }
	for _, tc := range []struct {
		name         string
		tree         *Tree
		wantErr      string // with default options
		wantExternal bool   // still fails with AllowExternalSymlinks
	}{
		{"ok", &Tree{Root: Directory{Files: []FileNode{{Name: "a", Digest: d}},
			Directories: []Directory{{Name: "sub", Symlinks: []SymlinkNode{{Name: "l", Target: "../a"}}}}}}, "", false},
		{"slash in name", &Tree{Root: Directory{Files: []FileNode{{Name: "a/b", Digest: d}}}}, "invalid tree entry name", true},
		{"dotdot name", &Tree{Root: Directory{Directories: []Directory{{Name: ".."}}}}, "invalid tree entry name", true},
		{"duplicate", &Tree{Root: Directory{Files: []FileNode{{Name: "a", Digest: d}}, Directories: []Directory{{Name: "a"}}}}, "duplicate", true},
		{"bad digest", &Tree{Root: Directory{Files: []FileNode{{Name: "a", Digest: Digest{Hash: "ABC"}}}}}, "invalid file digest", true},
		{"named root", &Tree{Root: Directory{Name: "x"}}, "invalid root", true},
		{"empty target", syms(SymlinkNode{Name: "l"}), "invalid symlink target", true},
		{"absolute", syms(SymlinkNode{Name: "l", Target: "/etc/passwd"}), "absolute target", false},
		{"escape", syms(SymlinkNode{Name: "l", Target: "../x"}), "escapes", false},
		{"chained escape", syms(SymlinkNode{Name: "up", Target: "."}, SymlinkNode{Name: "esc", Target: "up/../x"}), "escapes", false},
		{"cycle", syms(SymlinkNode{Name: "a", Target: "b/x"}, SymlinkNode{Name: "b", Target: "a"}), "cycle", false},
		{"dangling", syms(SymlinkNode{Name: "l", Target: ".cipd/pkgs/0/_current/tool"}), "does not resolve", false},
		{"through a file", &Tree{Root: Directory{Files: []FileNode{{Name: "f", Digest: d}},
			Symlinks: []SymlinkNode{{Name: "l", Target: "f/x"}}}}, "does not resolve", false},
		{"to a dir via a link", &Tree{Root: Directory{Directories: []Directory{{Name: "d", Files: []FileNode{{Name: "x", Digest: d}}}},
			Symlinks: []SymlinkNode{{Name: "l", Target: "d"}, {Name: "m", Target: "l/x"}}}}, "", false},
		{"relocation", &Tree{Root: Directory{Directories: []Directory{{Name: "d", Files: []FileNode{{Name: "x", Digest: d}}}}},
			Relocation: &Relocation{Vars: map[string]string{"WS": "/ws", "OUT": "/ws/out"}, Files: []string{"d/x"}}}, "", false},
		{"relocation of a dir", &Tree{Root: Directory{Directories: []Directory{{Name: "d"}}},
			Relocation: &Relocation{Vars: map[string]string{"WS": "/ws"}, Files: []string{"d"}}}, "not a file", true},
		{"relative relocation path", &Tree{Relocation: &Relocation{Vars: map[string]string{"WS": "ws"}}}, "absolute", true},
		{"unclean relocation path", &Tree{Relocation: &Relocation{Vars: map[string]string{"WS": "/ws/"}}}, "clean", true},
		{"relocation name with =", &Tree{Relocation: &Relocation{Vars: map[string]string{"A=B": "/ws"}}}, "invalid relocation variable name", true},
	} {
		err := tc.tree.Validate()
		if (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
			t.Errorf("%s: Validate() = %v, want error containing %q", tc.name, err, tc.wantErr)
		}
		err = tc.tree.ValidateWithOptions(ValidateOptions{AllowExternalSymlinks: true})
		if (err != nil) != tc.wantExternal {
			t.Errorf("%s: ValidateWithOptions(AllowExternalSymlinks) = %v, want error %v", tc.name, err, tc.wantExternal)
		}
	}
}

func TestPathMatcher(t *testing.T) {
	t.Parallel()
	match := PathMatcher([]string{"./gen/build/", "*.ninja", ".ninja_deps", "obj/*.o", "lib?.[ab]"})
	for p, want := range map[string]bool{
		"gen/build": true, "gen/build/x/y": true, "gen/buildx": false,
		"build.ninja": true, "a/b/toolchain.ninja": true, "build.ninja.d": false,
		".ninja_deps": true, "sub/.ninja_deps": true, "sub/x.ninja_deps": false,
		"obj/foo.o": true, "obj/sub/foo.o": false,
		"x/libc.a": true, "x/libc.so": false,
	} {
		if got := match(p); got != want {
			t.Errorf("match(%q) = %v, want %v", p, got, want)
		}
	}
	if all := PathMatcher([]string{"*"}); !all("a") || !all("a/b/.c") || PathMatcher(nil)("a") {
		t.Errorf(`PathMatcher("*") must match everything and PathMatcher(nil) nothing`)
	}
}

func writeFile(t *testing.T, root, rel string, data []byte, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildTreeExcludesAndSymlinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, root, "args.gn", []byte("is_debug = false\n"), 0o644)
	writeFile(t, root, "host_x64/tool", []byte("ELF"), 0o755)
	writeFile(t, root, "gen/build/bazel/output_base/abs", []byte("excluded"), 0o644)
	writeFile(t, root, ".ninja_lock", []byte("pid=123"), 0o644)
	writeFile(t, root, "sub/drop.tmp", []byte("drop"), 0o644)
	if err := os.Symlink("../../src/lib/foo.cc", filepath.Join(root, "sub", "src_link.cc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../args.gn", filepath.Join(root, "sub", "internal_link")); err != nil {
		t.Fatal(err)
	}
	excludes := []string{"gen/build/bazel/output_base", ".ninja_lock", "*.tmp"}

	if _, err := BuildTree(root, BuildOptions{Excludes: excludes}); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("BuildTree with confined symlinks = %v, want escape error", err)
	}
	built, err := BuildTree(root, BuildOptions{Excludes: excludes, AllowExternalSymlinks: true})
	if err != nil {
		t.Fatal(err)
	}
	want := &Tree{Root: Directory{
		Files: []FileNode{{Name: "args.gn", Digest: DigestBytes([]byte("is_debug = false\n"))}},
		Directories: []Directory{
			{Name: "gen", Directories: []Directory{{Name: "build", Directories: []Directory{{Name: "bazel"}}}}},
			{Name: "host_x64", Files: []FileNode{{Name: "tool", Digest: DigestBytes([]byte("ELF")), IsExecutable: true}}},
			{Name: "sub", Symlinks: []SymlinkNode{{Name: "internal_link", Target: "../args.gn"}, {Name: "src_link.cc", Target: "../../src/lib/foo.cc"}}},
		},
	}}
	if diff := cmp.Diff(want, built.Tree); diff != "" {
		t.Fatalf("BuildTree diff (-want +got):\n%s", diff)
	}
	if len(built.LocalFiles) != 2 || len(built.VirtualStubs) != 0 {
		t.Fatalf("LocalFiles = %v, VirtualStubs = %v", built.LocalFiles, built.VirtualStubs)
	}
}

// TestBuildTreeReadsCasfsXattrs checks that files casfs has not hydrated are recorded
// from their xattrs without being opened.
func TestBuildTreeReadsCasfsXattrs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hashed := DigestBytes(bytes.Repeat([]byte("rbe-output-1"), 200))
	stubbed := DigestBytes(bytes.Repeat([]byte("rbe-output-2"), 150))
	// casfs reports the logical size for cas_type_ari inodes and 0 for ari_size stubs.
	hashedPath := writeFile(t, root, "obj/a.o", make([]byte, hashed.SizeBytes), 0o000)
	stubbedPath := writeFile(t, root, "obj/b.o", nil, 0o111)
	writeFile(t, root, "args.gn", []byte("x"), 0o644)
	xattrs := map[string]map[string]string{
		hashedPath:  {CasfsRBEARIHashXattr: hashed.Hash},
		stubbedPath: {CasfsARISizeXattr: fmt.Sprintf("rbe:%s:%d:%d", stubbed.Hash, stubbed.SizeBytes, stubbed.SizeBytes)},
	}
	built, err := BuildTree(root, BuildOptions{GetXattr: func(p, attr string) ([]byte, error) {
		if v, ok := xattrs[p][attr]; ok {
			return []byte(v), nil
		}
		return nil, syscall.ENODATA
	}})
	if err != nil {
		t.Fatalf("BuildTree opened an unreadable stub: %v", err)
	}
	wantStubs := map[Digest]string{hashed: hashedPath, stubbed: stubbedPath}
	if diff := cmp.Diff(wantStubs, built.VirtualStubs); diff != "" {
		t.Fatalf("VirtualStubs diff (-want +got):\n%s", diff)
	}
	if len(built.LocalFiles) != 1 {
		t.Fatalf("LocalFiles = %v, want only args.gn", built.LocalFiles)
	}
	if got := built.Tree.Root.Directories[0].Files[1]; got.Digest != stubbed || !got.IsExecutable {
		t.Fatalf("obj/b.o = %+v, want digest %v, executable", got, stubbed)
	}
}

func TestBuildTreeTrustReproxyXattr(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	valid := DigestBytes(bytes.Repeat([]byte("rbe-elf"), 100))
	overwrittenBody := []byte("modified after rbe")
	overwrittenWant := DigestBytes(overwrittenBody)
	malformedBody := []byte("plain-content")
	malformedWant := DigestBytes(malformedBody)

	// Unreadable 0o000 mode proves valid xattr hits never open the file, while
	// TrustReproxyXattr=false attempts DigestFile and fails with permission denied.
	validPath := writeFile(t, root, "obj/valid.o", make([]byte, valid.SizeBytes), 0o000)
	overwrittenPath := writeFile(t, root, "obj/overwritten.o", overwrittenBody, 0o644)
	malformedPath := writeFile(t, root, "obj/malformed.o", malformedBody, 0o644)
	bareHexPath := writeFile(t, root, "obj/barehex.o", malformedBody, 0o644)

	xattrs := map[string]map[string]string{
		validPath:       {ReproxySHA256Xattr: valid.String()},
		overwrittenPath: {ReproxySHA256Xattr: valid.String()}, // size 700 != 18 -> rehash
		malformedPath:   {ReproxySHA256Xattr: "not-a-digest"},
		bareHexPath:     {ReproxySHA256Xattr: malformedWant.Hash}, // missing /<size> -> rehash
	}
	mockGet := func(p, attr string) ([]byte, error) {
		if v, ok := xattrs[p][attr]; ok {
			return []byte(v), nil
		}
		return nil, syscall.ENODATA
	}

	if _, err := BuildTree(root, BuildOptions{GetXattr: mockGet}); err == nil {
		t.Fatal("BuildTree with TrustReproxyXattr=false succeeded on 0o000 file, want open error")
	}

	built, err := BuildTree(root, BuildOptions{TrustReproxyXattr: true, GetXattr: mockGet})
	if err != nil {
		t.Fatalf("BuildTree(TrustReproxyXattr=true): %v", err)
	}
	if diff := cmp.Diff(map[Digest]string{valid: validPath}, built.VirtualStubs); diff != "" {
		t.Fatalf("VirtualStubs diff (-want +got):\n%s", diff)
	}
	gotByName := map[string]Digest{}
	for _, f := range built.Tree.Root.Directories[0].Files {
		gotByName[f.Name] = f.Digest
	}
	wantByName := map[string]Digest{
		"valid.o":       valid,
		"overwritten.o": overwrittenWant,
		"malformed.o":   malformedWant,
		"barehex.o":     malformedWant,
	}
	if diff := cmp.Diff(wantByName, gotByName); diff != "" {
		t.Fatalf("file digests diff (-want +got):\n%s", diff)
	}
}

func TestBuildTreeHardlinkDedup(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("hardlink inode dedup is Linux-only")
	}
	root := t.TempDir()
	body := bytes.Repeat([]byte("unstripped-elf-payload"), 4096)
	want := DigestBytes(body)
	orig := writeFile(t, root, "a/bin", body, 0o755)
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "b", "bin")
	if err := os.Link(orig, link); err != nil {
		t.Fatal(err)
	}
	// Separate file with identical bytes but a distinct inode.
	other := writeFile(t, root, "c/bin", body, 0o755)
	_ = other

	built, err := BuildTree(root, BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(built.Tree.Root.Directories) != 3 {
		t.Fatalf("dirs = %d, want 3", len(built.Tree.Root.Directories))
	}
	for _, d := range built.Tree.Root.Directories {
		if len(d.Files) != 1 || d.Files[0].Digest != want {
			t.Fatalf("%s files = %+v, want digest %v", d.Name, d.Files, want)
		}
	}
	if got := built.LocalFiles[want]; got != orig {
		t.Fatalf("LocalFiles[%v] = %q, want %q", want, got, orig)
	}
	// Confirm hardlinkKey identifies orig and link as the same inode, and other as distinct.
	fiOrig, _ := os.Lstat(orig)
	fiLink, _ := os.Lstat(link)
	fiOther, _ := os.Lstat(other)
	kOrig, okOrig := hardlinkKey(fiOrig)
	kLink, okLink := hardlinkKey(fiLink)
	_, okOther := hardlinkKey(fiOther)
	if !okOrig || !okLink || kOrig != kLink {
		t.Fatalf("hardlinkKey mismatch: orig=(%v,%v) link=(%v,%v)", kOrig, okOrig, kLink, okLink)
	}
	if okOther {
		t.Fatalf("single-link file unexpectedly returned hardlinkKey=true")
	}
}

func TestBuildTreeRelocationVars(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	root := filepath.Join(ws, "out", "x")
	withPrefix := []byte("command = " + ws + "/prebuilt/gn\n")
	writeFile(t, root, "build.ninja", withPrefix, 0o644)
	writeFile(t, root, "gen/a.json", []byte(`{"src": "../../src"}`), 0o644)
	writeFile(t, root, "gen/sdk.txt", []byte("/opt/sdk/bin/tool\n"), 0o644) // the other variable
	writeFile(t, root, "gen/b.json", []byte("\x00"+ws), 0o644)              // binary
	writeFile(t, root, "bin.map", withPrefix, 0o644)                        // excluded from the scan
	writeFile(t, root, "stub.txt", withPrefix, 0o644)                       // resolved from xattrs
	stubPath := filepath.Join(root, "stub.txt")
	getXattr := func(p, attr string) ([]byte, error) {
		if p == stubPath && attr == CasfsRBEARIHashXattr {
			return []byte(DigestBytes(withPrefix).Hash), nil
		}
		return nil, syscall.ENODATA
	}
	wantFiles := []string{"build.ninja", "gen/sdk.txt"}
	wantSkipped := []RelocationSkip{{"gen/b.json", "binary"}}
	if runtime.GOOS == "linux" {
		// Each name of a hardlinked file is listed, even when another name of the
		// same inode is hashed first without being scanned.
		if err := os.Link(filepath.Join(root, "bin.map"), filepath.Join(root, "linked.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(root, "build.ninja"), filepath.Join(root, "gen", "linked.ninja")); err != nil {
			t.Fatal(err)
		}
		wantFiles = []string{"build.ninja", "gen/linked.ninja", "gen/sdk.txt", "linked.txt"}
		// Likewise for skipped files: a.map is excluded, z.bin is reported.
		writeFile(t, root, "a.map", []byte("\x00"+ws), 0o644)
		if err := os.Link(filepath.Join(root, "a.map"), filepath.Join(root, "z.bin")); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(root, "gen", "b.json"), filepath.Join(root, "gen", "b2.json")); err != nil {
			t.Fatal(err)
		}
		wantSkipped = append(wantSkipped, RelocationSkip{"gen/b2.json", "binary"}, RelocationSkip{"z.bin", "binary"})
	}

	vars := map[string]string{"WS": ws, "SDK": "/opt/sdk"}
	built, err := BuildTree(root, BuildOptions{RelocationVars: vars, RelocatableExcludes: []string{"*.map"}, GetXattr: getXattr})
	if err != nil {
		t.Fatal(err)
	}
	want := &Relocation{Vars: vars, Files: wantFiles}
	if diff := cmp.Diff(want, built.Tree.Relocation); diff != "" {
		t.Fatalf("Relocation diff (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantSkipped, built.RelocationSkipped); diff != "" {
		t.Fatalf("RelocationSkipped diff (-want +got):\n%s", diff)
	}
	plain, err := BuildTree(root, BuildOptions{GetXattr: getXattr})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Tree.Relocation != nil || !cmp.Equal(plain.Tree.Root, built.Tree.Root) {
		t.Fatalf("scanning changed the tree: %+v", plain.Tree.Relocation)
	}

	raw, err := MarshalManifest(Manifest{RBEInstance: "projects/p/instances/i", Tree: built.Tree})
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalManifest(raw, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(built.Tree, got.Tree); diff != "" {
		t.Fatalf("round-trip diff (-want +got):\n%s", diff)
	}
}

func TestScanWriter(t *testing.T) {
	t.Parallel()
	w := newScanWriter([][]byte{[]byte("/a/fuchsia"), []byte("/sdk")})
	for _, p := range []string{strings.Repeat("x", textSniffBytes-4), "x/a/f", "uchs", "ia\x00"} {
		w.Write([]byte(p))
	}
	if !w.found || w.binary {
		t.Errorf("split needle, NUL after 32 KiB: found=%v binary=%v; want true, false", w.found, w.binary)
	}
	w = newScanWriter([][]byte{[]byte("/a/fuchsia")})
	w.Write([]byte("text\x00/a/fuchs"))
	if w.found || !w.binary {
		t.Errorf("partial needle, early NUL: found=%v binary=%v; want false, true", w.found, w.binary)
	}
	// Short needle on the very first write (len(p) < keep).
	w = newScanWriter([][]byte{[]byte("/a/fuchsia"), []byte("/sdk")})
	w.Write([]byte("/sdk"))
	if !w.found || w.binary {
		t.Errorf("short first write: found=%v binary=%v; want true, false", w.found, w.binary)
	}
	// 1-byte-at-a-time streaming across seam.
	w = newScanWriter([][]byte{[]byte("/a/fuchsia")})
	for _, b := range []byte("prefix/a/fuchsiasuffix") {
		w.Write([]byte{b})
	}
	if !w.found || w.binary {
		t.Errorf("1-byte streaming: found=%v binary=%v; want true, false", w.found, w.binary)
	}
}

func TestBuildTreeParallelMatchesSerial(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ws := "/work/fuchsia"
	for i := range 20 {
		dir := filepath.Join("sub", fmt.Sprintf("d%02d", i))
		writeFile(t, root, filepath.Join(dir, "keep.txt"), []byte(fmt.Sprintf("file %d in %s/out\n", i, ws)), 0o644)
		writeFile(t, root, filepath.Join(dir, "plain.o"), bytes.Repeat([]byte{byte(i)}, 4096), 0o644)
		writeFile(t, root, filepath.Join(dir, "bin.elf"), append([]byte("\x7fELF\x00"), []byte(ws)...), 0o755)
		writeFile(t, root, filepath.Join(dir, "skip.map"), []byte(ws+"/ignored"), 0o644)
	}
	// Hardlink whose first path in sorted order is excluded from relocation scan
	// (*.map) and whose second path is scanned: both paths must hash once and
	// only the second path must appear in Relocation.Files.
	hlFirst := writeFile(t, root, "a_excl.map", []byte(ws+"/shared"), 0o644)
	if err := os.Link(hlFirst, filepath.Join(root, "z_scan.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("z_scan.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	stubDigest := DigestBytes([]byte("virtual-stub"))
	stubPath := writeFile(t, root, "sub/d05/stub.o", make([]byte, stubDigest.SizeBytes), 0o000)
	getXattr := func(p, attr string) ([]byte, error) {
		if p == stubPath && attr == CasfsRBEARIHashXattr {
			return []byte(stubDigest.Hash), nil
		}
		return nil, syscall.ENODATA
	}
	baseOpts := BuildOptions{
		RelocationVars:      map[string]string{"WS": ws},
		RelocatableExcludes: []string{"*.map"},
		GetXattr:            getXattr,
	}
	serialOpts := baseOpts
	serialOpts.Workers = 1
	want, err := BuildTree(root, serialOpts)
	if err != nil {
		t.Fatalf("serial BuildTree: %v", err)
	}
	parOpts := baseOpts
	parOpts.Workers = 16
	got, err := BuildTree(root, parOpts)
	if err != nil {
		t.Fatalf("parallel BuildTree: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("parallel vs serial BuildResult diff (-want +got):\n%s", diff)
	}
	if !slices.Contains(got.Tree.Relocation.Files, "z_scan.txt") || slices.Contains(got.Tree.Relocation.Files, "a_excl.map") {
		t.Fatalf("hardlink relocation mismatch: %v", got.Tree.Relocation.Files)
	}
}

func TestBuildTreeHardlinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("hardlink detection uses Linux Stat_t")
	}
	base := t.TempDir()
	root := filepath.Join(base, "out")
	outside := filepath.Join(base, "outside.bin")

	// Group 1: local ELF + .build-id entry.
	elf := writeFile(t, root, "exe.unstripped/foo", []byte("\x7fELFfoo"), 0o755)
	if err := os.MkdirAll(filepath.Join(root, ".build-id/aa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(elf, filepath.Join(root, ".build-id/aa/1111.debug")); err != nil {
		t.Fatal(err)
	}

	// Group 2: hardlinked virtual casfs stub (must record group without reading file).
	stub := writeFile(t, root, "exe.unstripped/stub", []byte("unreadable-stub"), 0o755)
	if err := os.MkdirAll(filepath.Join(root, ".build-id/bb"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(stub, filepath.Join(root, ".build-id/bb/2222.debug")); err != nil {
		t.Fatal(err)
	}
	stubDigest := DigestBytes([]byte("real-remote-blob"))

	// Singleton whose other link is outside rootDir -> must NOT get a HardlinkGroup.
	ext := writeFile(t, root, "linked_outside", []byte("ext"), 0o644)
	if err := os.Link(ext, outside); err != nil {
		t.Fatal(err)
	}

	// Singleton whose other link is excluded -> must NOT get a HardlinkGroup.
	excl := writeFile(t, root, "linked_excluded", []byte("excl"), 0o644)
	if err := os.Link(excl, filepath.Join(root, "ignored_link")); err != nil {
		t.Fatal(err)
	}

	// Regular unlinked file.
	writeFile(t, root, "plain", []byte("plain"), 0o644)

	res, err := BuildTree(root, BuildOptions{
		Excludes: []string{"ignored_link"},
		GetXattr: func(p, attr string) ([]byte, error) {
			if attr == CasfsARISizeXattr && (strings.HasSuffix(p, "exe.unstripped/stub") || strings.HasSuffix(p, "bb/2222.debug")) {
				return fmt.Appendf(nil, "rbe:%s:%d:%d", stubDigest.Hash, stubDigest.SizeBytes, stubDigest.SizeBytes), nil
			}
			return nil, syscall.ENODATA
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	groups := map[string]string{}
	var walk func(rel string, d Directory)
	walk = func(rel string, d Directory) {
		for _, f := range d.Files {
			if f.HardlinkGroup != "" {
				groups[joinRel(rel, f.Name)] = f.HardlinkGroup
			}
		}
		for _, sub := range d.Directories {
			walk(joinRel(rel, sub.Name), sub)
		}
	}
	walk("", res.Tree.Root)

	want := map[string]string{
		".build-id/aa/1111.debug": "1",
		"exe.unstripped/foo":      "1",
		".build-id/bb/2222.debug": "2",
		"exe.unstripped/stub":     "2",
	}
	if diff := cmp.Diff(want, groups); diff != "" {
		t.Errorf("hardlink groups diff (-want +got):\n%s", diff)
	}
}

func TestValidateHardlinkGroupMismatch(t *testing.T) {
	t.Parallel()
	d1 := DigestBytes([]byte("one"))
	d2 := DigestBytes([]byte("two"))
	for _, tc := range []struct {
		name string
		tree *Tree
	}{
		{"digest mismatch", &Tree{Root: Directory{Files: []FileNode{
			{Name: "a", Digest: d1, HardlinkGroup: "1"},
			{Name: "b", Digest: d2, HardlinkGroup: "1"},
		}}}},
		{"mode mismatch", &Tree{Root: Directory{Files: []FileNode{
			{Name: "a", Digest: d1, IsExecutable: false, HardlinkGroup: "1"},
			{Name: "b", Digest: d1, IsExecutable: true, HardlinkGroup: "1"},
		}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.tree.Validate(); err == nil || !strings.Contains(err.Error(), "hardlink group") {
				t.Errorf("Validate() = %v, want hardlink group error", err)
			}
		})
	}
}
