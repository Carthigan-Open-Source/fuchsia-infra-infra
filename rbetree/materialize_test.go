// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// recordXattrs returns a SetXattr hook that records casfs.ari_size values by path
// relative to destDir.
func recordXattrs(destDir string) (func(p, attr string, data []byte) error, map[string]string) {
	var mu sync.Mutex
	got := map[string]string{}
	return func(p, attr string, data []byte) error {
		if attr != CasfsARISizeXattr {
			return fmt.Errorf("unexpected xattr %q", attr)
		}
		rel, err := filepath.Rel(destDir, p)
		mu.Lock()
		defer mu.Unlock()
		got[filepath.ToSlash(rel)] = string(data)
		return err
	}, got
}

func ari(d Digest) string {
	return fmt.Sprintf("rbe:%s:%d:%d", d.Hash, d.SizeBytes, d.SizeBytes)
}

func TestMaterialize(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	const perDir = 3*leafChunk/2 + 7 // spans chunk boundaries inside one directory
	var dirs []Directory
	wantARI := map[string]string{}
	wantExec := map[string]bool{}
	for d := range 3 {
		var files []FileNode
		for i := range perDir {
			f := FileNode{Name: fmt.Sprintf("out_%04d.o", i), Digest: DigestBytes(fmt.Appendf(nil, "%d-%d", d, i)), IsExecutable: i%7 == 0}
			files = append(files, f)
			rel := fmt.Sprintf("d%d/obj/%s", d, f.Name)
			wantARI[rel], wantExec[rel] = ari(f.Digest), f.IsExecutable
		}
		dirs = append(dirs, Directory{Name: fmt.Sprintf("d%d", d), Directories: []Directory{{
			Name:     "obj",
			Files:    files,
			Symlinks: []SymlinkNode{{Name: "link.o", Target: "out_0000.o"}, {Name: "src.cc", Target: "../../../../src/main.cc"}},
		}}})
	}
	tree := &Tree{Root: Directory{Directories: dirs}}

	workspace := t.TempDir()
	srcFile := writeFile(t, workspace, "src/main.cc", []byte("int main() {}\n"), 0o644)
	srcTime := time.Date(2026, 11, 4, 12, 0, 0, 555000000, time.UTC)
	if err := sysLutimesNano(srcFile, srcTime); err != nil {
		t.Fatal(err)
	}
	destDir := filepath.Join(workspace, "out", "default")
	// Existing entries that Materialize must replace: a written file, a non-empty
	// directory and a symlink at stub paths, a stub with the wrong mode, and a file
	// where a directory belongs.
	writeFile(t, destDir, "d0/obj/out_0002.o/child", nil, 0o644)
	writeFile(t, destDir, "d0/obj/out_0001.o", []byte("dirty"), 0o600)
	writeFile(t, destDir, "d0/obj/out_0007.o", nil, 0o600)
	if err := os.Symlink("elsewhere", filepath.Join(destDir, "d0/obj/out_0003.o")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, destDir, "d1", []byte("not a directory"), 0o644)

	setXattr, gotARI := recordXattrs(destDir)
	clampTime := time.Date(2026, 11, 18, 23, 0, 0, 987654321, time.UTC)
	opts := MaterializeOptions{Workers: 16, ClampMtime: &clampTime, SetXattr: setXattr}
	if err := Materialize(context.Background(), destDir, tree, opts); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("Materialize with confined symlinks = %v, want escape error", err)
	}
	opts.AllowExternalSymlinks = true
	if err := Materialize(context.Background(), destDir, tree, opts); err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if diff := cmp.Diff(wantARI, gotARI); diff != "" {
		t.Fatalf("casfs.ari_size diff (-want +got):\n%s", diff)
	}

	visited := 0
	err := filepath.Walk(destDir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		visited++
		rel, _ := filepath.Rel(destDir, p)
		if fi.ModTime().UnixNano() != clampTime.UnixNano() {
			return fmt.Errorf("mtime(%s) = %v, want %v", rel, fi.ModTime(), clampTime)
		}
		if exec, ok := wantExec[filepath.ToSlash(rel)]; ok {
			wantMode := os.FileMode(0o644)
			if exec {
				wantMode = 0o755
			}
			if !fi.Mode().IsRegular() || fi.Mode().Perm() != wantMode || fi.Size() != 0 {
				return fmt.Errorf("%s: mode %v size %d, want regular %v size 0", rel, fi.Mode(), fi.Size(), wantMode)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 1 root + 3 dN + 3 dN/obj + 3*perDir stubs + 6 symlinks.
	if want := 7 + 3*perDir + 6; visited != want {
		t.Fatalf("visited %d entries, want %d", visited, want)
	}
	if target, err := os.Readlink(filepath.Join(destDir, "d2/obj/link.o")); err != nil || target != "out_0000.o" {
		t.Fatalf("Readlink(d2/obj/link.o) = %q, %v", target, err)
	}
	if fi, err := os.Stat(srcFile); err != nil || !fi.ModTime().Equal(srcTime) {
		t.Fatalf("symlink target mtime changed: %v, %v", fi.ModTime(), err)
	}
}

func TestMaterializeDirectDownload(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	content := map[string]string{"build.ninja": "subninja a.ninja\n", "sub/a.ninja": "rule r\n", "sub/.ninja_deps": "deps"}
	tree := &Tree{Root: Directory{
		Files: []FileNode{
			{Name: "build.ninja", Digest: DigestBytes([]byte(content["build.ninja"]))},
			{Name: "foo.o", Digest: DigestBytes([]byte("elf"))},
		},
		Directories: []Directory{{Name: "sub", Files: []FileNode{
			{Name: ".ninja_deps", Digest: DigestBytes([]byte(content["sub/.ninja_deps"]))},
			{Name: "a.ninja", Digest: DigestBytes([]byte(content["sub/a.ninja"])), IsExecutable: true},
		}}},
	}}
	destDir := t.TempDir()
	setXattr, gotARI := recordXattrs(destDir)
	clampTime := time.Date(2026, 11, 16, 8, 30, 0, 123456789, time.UTC)
	var got []DownloadFile
	opts := MaterializeOptions{
		ClampMtime:     &clampTime,
		SetXattr:       setXattr,
		DirectDownload: func(rel string, _ FileNode) bool { return rel != "foo.o" },
	}
	if err := Materialize(context.Background(), destDir, tree, opts); err == nil || !strings.Contains(err.Error(), "Download is required") {
		t.Fatalf("Materialize without Download = %v, want error", err)
	}
	opts.Download = func(_ context.Context, dir string, files []DownloadFile) error {
		got = files
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f.RelPath), []byte(content[f.RelPath]), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	if err := Materialize(context.Background(), destDir, tree, opts); err != nil {
		t.Fatal(err)
	}
	want := []DownloadFile{
		{RelPath: "build.ninja", Digest: tree.Root.Files[0].Digest},
		{RelPath: "sub/.ninja_deps", Digest: tree.Root.Directories[0].Files[0].Digest},
		{RelPath: "sub/a.ninja", Digest: tree.Root.Directories[0].Files[1].Digest, IsExecutable: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("Download files diff (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]string{"foo.o": ari(DigestBytes([]byte("elf")))}, gotARI); diff != "" {
		t.Fatalf("stubs diff (-want +got):\n%s", diff)
	}
	for _, rel := range []string{".", "build.ninja", "sub", "sub/a.ninja"} {
		fi, err := os.Lstat(filepath.Join(destDir, rel))
		if err != nil || fi.ModTime().UnixNano() != clampTime.UnixNano() {
			t.Fatalf("mtime(%s) = %v, %v; want %v", rel, fi.ModTime(), err, clampTime)
		}
	}
}

func TestMaterializeRelocate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	const prod = "/producer/ws/fuchsia"
	content := map[string]string{
		"build.ninja":         "command = " + prod + "/prebuilt/gn --root=" + prod + " -C " + prod + "/out/x\n",
		"gen/bazel.sh.config": "_BAZEL_WORKSPACE=" + prod + "/out/x/gen/ws\n",
		"gen/other.json":      "{\"a\": \"" + prod + "\"}\n",
	}
	node := func(name, rel string, exec bool) FileNode {
		return FileNode{Name: name, Digest: DigestBytes([]byte(content[rel])), IsExecutable: exec}
	}
	tree := &Tree{
		Root: Directory{
			Files: []FileNode{node("build.ninja", "build.ninja", false)},
			Directories: []Directory{{Name: "gen", Files: []FileNode{
				node("bazel.sh.config", "gen/bazel.sh.config", true),
				node("other.json", "gen/other.json", false),
			}}},
			Symlinks: []SymlinkNode{
				{Name: "in_root", Target: prod + "/out/x/gen"},
				{Name: "in_prefix", Target: prod + "/prebuilt/tool"},
				{Name: "sibling", Target: prod + "2/x"},
				{Name: "system", Target: "/usr/bin/env"},
				{Name: "rel", Target: "../../src"},
			},
		},
		Relocation: &Relocation{
			Vars:  map[string]string{"FUCHSIA_DIR": prod, "FUCHSIA_BUILD_DIR": prod + "/out/x"},
			Files: []string{"build.ninja", "gen/bazel.sh.config"},
		},
	}
	download := func(_ context.Context, dir string, files []DownloadFile) error {
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f.RelPath), []byte(content[f.RelPath]), 0o644); err != nil {
				return err
			}
			if f.IsExecutable {
				if err := os.Chmod(filepath.Join(dir, f.RelPath), 0o755); err != nil {
					return err
				}
			}
		}
		return nil
	}
	clampTime := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name           string
		relocate       map[string]string
		noRelocation   bool
		wantErr        string
		wantFiles      map[string]string // downloaded files
		wantLinks      map[string]string
		wantStubsCount int
	}{
		{
			// FUCHSIA_BUILD_DIR is under FUCHSIA_DIR; the longer match wins. EXTRA isn't in the tree.
			name:     "both",
			relocate: map[string]string{"FUCHSIA_DIR": "/c/fuchsia", "FUCHSIA_BUILD_DIR": "/c/fuchsia/out/y", "EXTRA": "/x"},
			wantFiles: map[string]string{
				"build.ninja":         "command = /c/fuchsia/prebuilt/gn --root=/c/fuchsia -C /c/fuchsia/out/y\n",
				"gen/bazel.sh.config": "_BAZEL_WORKSPACE=/c/fuchsia/out/y/gen/ws\n",
			},
			wantLinks: map[string]string{
				"in_root": "/c/fuchsia/out/y/gen", "in_prefix": "/c/fuchsia/prebuilt/tool",
				"sibling": prod + "2/x", "system": "/usr/bin/env", "rel": "../../src",
			},
			wantStubsCount: 1,
		},
		{
			name:     "build dir elsewhere",
			relocate: map[string]string{"FUCHSIA_DIR": "/c/fuchsia", "FUCHSIA_BUILD_DIR": "/scratch/out"},
			wantFiles: map[string]string{
				"build.ninja":         "command = /c/fuchsia/prebuilt/gn --root=/c/fuchsia -C /scratch/out\n",
				"gen/bazel.sh.config": "_BAZEL_WORKSPACE=/scratch/out/gen/ws\n",
			},
			wantLinks:      map[string]string{"in_root": "/scratch/out/gen", "in_prefix": "/c/fuchsia/prebuilt/tool"},
			wantStubsCount: 1,
		},
		{
			name:           "same paths",
			relocate:       map[string]string{"FUCHSIA_DIR": prod, "FUCHSIA_BUILD_DIR": prod + "/out/x"},
			wantLinks:      map[string]string{"in_root": prod + "/out/x/gen"},
			wantStubsCount: 3,
		},
		{
			name:     "missing name",
			relocate: map[string]string{"FUCHSIA_DIR": "/c/fuchsia"},
			wantErr:  "not given: FUCHSIA_BUILD_DIR",
		},
		{
			name:           "tree without relocation",
			relocate:       map[string]string{"FUCHSIA_DIR": "/c/fuchsia"},
			noRelocation:   true,
			wantLinks:      map[string]string{"in_root": prod + "/out/x/gen"},
			wantStubsCount: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := *tree
			if tc.noRelocation {
				tr.Relocation = nil
			}
			destDir := t.TempDir()
			setXattr, gotARI := recordXattrs(destDir)
			opts := MaterializeOptions{
				AllowExternalSymlinks: true,
				ClampMtime:            &clampTime,
				SetXattr:              setXattr,
				Download:              download,
				Relocate:              tc.relocate,
			}
			if tc.wantErr != "" {
				if err := Materialize(context.Background(), destDir, &tr, opts); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Materialize = %v, want error containing %q", err, tc.wantErr)
				}
				return
			}
			if err := Materialize(context.Background(), destDir, &tr, opts); err != nil {
				t.Fatal(err)
			}
			for rel, want := range tc.wantFiles {
				p := filepath.Join(destDir, rel)
				if b, err := os.ReadFile(p); err != nil || string(b) != want {
					t.Errorf("%s = %q, %v; want %q", rel, b, err, want)
				}
				if fi, err := os.Lstat(p); err != nil || fi.ModTime().UnixNano() != clampTime.UnixNano() {
					t.Errorf("mtime(%s) = %v, %v; want %v", rel, fi.ModTime(), err, clampTime)
				}
			}
			if len(tc.wantFiles) > 0 {
				if fi, err := os.Stat(filepath.Join(destDir, "gen/bazel.sh.config")); err != nil || fi.Mode().Perm() != 0o755 {
					t.Errorf("gen/bazel.sh.config mode = %v, %v; want 0755", fi.Mode(), err)
				}
			}
			if len(gotARI) != tc.wantStubsCount {
				t.Errorf("stubs = %v, want %d", gotARI, tc.wantStubsCount)
			}
			for name, want := range tc.wantLinks {
				if got, err := os.Readlink(filepath.Join(destDir, name)); err != nil || got != want {
					t.Errorf("Readlink(%s) = %q, %v; want %q", name, got, err, want)
				}
			}
		})
	}
}

func TestReplaceStream(t *testing.T) {
	t.Parallel()
	// Longest old path first, as Relocations orders them.
	pairs := []string{"/w/fuchsia/out/x", "/c/f/out/y", "/w/fuchsia", "/c/f"}
	r := strings.NewReplacer(pairs...)
	inputs := []string{
		"",
		"no paths here",
		"cmd = /w/fuchsia/out/x/gen and /w/fuchsia/src",
		"/w/fuchsia",
		"/w/fuchs",                      // a prefix of an old path at EOF
		"//w/fuchsia//w/fuchsia/out/x/", // adjacent and overlapping candidates
		"/w/fuchsia2/out/x",             // literal replace, like strings.Replacer
	}
	rng := rand.New(rand.NewPCG(1, 2))
	alphabet := []string{"/", "w", "/w/", "fuchsia", "/out", "/x", "a", "\n", "/w/fuchsia", "/w/fuchsia/out/x"}
	for range 200 {
		var b strings.Builder
		for range rng.IntN(60) {
			b.WriteString(alphabet[rng.IntN(len(alphabet))])
		}
		inputs = append(inputs, b.String())
	}
	for _, in := range inputs {
		want := r.Replace(in)
		// Chunks of 1 byte up to larger than the input split matches at every offset.
		for _, chunk := range []int{1, 2, 3, 7, 16, 1 << 10} {
			var got bytes.Buffer
			if err := replaceStream(&got, strings.NewReader(in), pairs, chunk); err != nil {
				t.Fatal(err)
			}
			if got.String() != want {
				t.Errorf("replaceStream(%q, chunk %d) = %q, want %q", in, chunk, got.String(), want)
			}
		}
	}
}

func TestRelocateFileKeepsMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "tool.sh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexec /w/fuchsia/prebuilt/x\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := relocateFile(p, []string{"/w/fuchsia", "/c/f"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := "#!/bin/sh\nexec /c/f/prebuilt/x\n"; string(got) != want {
		t.Errorf("contents = %q, want %q", got, want)
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v (err %v), want 0755", info.Mode().Perm(), err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("dir has %d entries, want 1 (temporary file left behind)", len(entries))
	}
}
