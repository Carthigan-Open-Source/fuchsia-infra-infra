// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

const (
	// DefaultMaterializeWorkers is the default number of goroutines Materialize uses.
	DefaultMaterializeWorkers = 16

	// leafChunk is how many consecutive leaves (tree order, so mostly one directory) a
	// worker claims at a time. Claiming one leaf at a time puts every worker in the
	// same directory, where they contend on its lock.
	leafChunk = 500
)

// DownloadFile is a file that Materialize writes with its contents instead of as a stub.
type DownloadFile struct {
	// RelPath is slash-separated and relative to the destination directory.
	RelPath      string
	Digest       Digest
	IsExecutable bool
}

// MaterializeOptions configures Materialize.
type MaterializeOptions struct {
	// Workers sets the concurrency for each phase. Values <= 0 mean
	// DefaultMaterializeWorkers.
	Workers int

	// AllowExternalSymlinks permits symlinks that leave destDir (see ValidateOptions).
	AllowExternalSymlinks bool

	// ClampMtime, when non-nil, sets the mtime of every created file, symlink and
	// directory (including destDir) to this exact time.
	ClampMtime *time.Time

	// DirectDownload, when non-nil, selects files (by slash-separated relative path)
	// to write with their contents via Download instead of as casfs stubs.
	DirectDownload func(relPath string, f FileNode) bool

	// Download writes the selected files under destDir. Their parent directories
	// already exist. Required when DirectDownload selects any file.
	Download func(ctx context.Context, destDir string, files []DownloadFile) error

	// SetXattr overrides extended attribute writes (for tests).
	SetXattr func(path, attr string, data []byte) error

	// Relocate maps relocation variable names to paths on this host. If the tree
	// has a Relocation, each of its Vars paths is replaced with the path given
	// here under the same name, in the contents of its Files (which are
	// downloaded) and at the start of absolute symlink targets. Every name the
	// tree records must be given; names it doesn't record are ignored.
	Relocate map[string]string
}

// Relocations returns the old, new pairs of path replacements that Materialize makes
// in t with opts, longest old path first, or nil if they change nothing. It fails if
// t records a relocation variable that opts.Relocate doesn't give.
func (opts *MaterializeOptions) Relocations(t *Tree) ([]string, error) {
	if t.Relocation == nil {
		return nil, nil
	}
	var missing, names []string
	for name := range t.Relocation.Vars {
		if _, ok := opts.Relocate[name]; ok {
			names = append(names, name)
		} else {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("the tree records relocation variables that were not given: %s", strings.Join(missing, ", "))
	}
	vars := t.Relocation.Vars
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(len(vars[b])-len(vars[a]), strings.Compare(a, b)) })
	var pairs []string
	changes := false
	for _, name := range names {
		pairs = append(pairs, vars[name], opts.Relocate[name])
		changes = changes || vars[name] != opts.Relocate[name]
	}
	if !changes {
		return nil, nil
	}
	return pairs, nil
}

// relocateTarget applies the first pair whose old path is a leading path of target.
func relocateTarget(target string, pairs []string) string {
	for i := 0; i < len(pairs); i += 2 {
		if rest, ok := strings.CutPrefix(target, pairs[i]); ok && (rest == "" || rest[0] == '/') {
			return pairs[i+1] + rest
		}
	}
	return target
}

// relocateChunkBytes is how much of a file relocateFile reads at a time.
const relocateChunkBytes = 1 << 20

// relocateFile rewrites the file at p, which Download just wrote, replacing the old
// paths in pairs with their new paths. It streams the file through a temporary file
// in the same directory, so memory use doesn't grow with the file's size.
func relocateFile(p string, pairs []string) (err error) {
	in, err := os.Open(p)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".relocate-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	w := bufio.NewWriterSize(out, relocateChunkBytes)
	if err := replaceStream(w, in, pairs, relocateChunkBytes); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := out.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), p)
}

// replaceStream copies r to w. At each position it replaces the first old path in
// pairs (old, new, ...) that starts there, like strings.NewReplacer(pairs...), while
// holding at most chunkBytes plus the longest old path in memory. Old paths
// are absolute, so every match starts with '/'.
func replaceStream(w io.Writer, r io.Reader, pairs []string, chunkBytes int) error {
	type pair struct{ old, new []byte }
	var ps []pair
	maxOld := 0
	for i := 0; i+1 < len(pairs); i += 2 {
		ps = append(ps, pair{[]byte(pairs[i]), []byte(pairs[i+1])})
		maxOld = max(maxOld, len(pairs[i]))
	}
	chunk := make([]byte, chunkBytes)
	buf := make([]byte, 0, chunkBytes+maxOld)
	for eof := false; !eof; {
		n, err := io.ReadFull(r, chunk)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			eof = true
		} else if err != nil {
			return err
		}
		buf = append(buf, chunk[:n]...)
		// A match starting before limit lies entirely in buf; past it, wait for more data.
		limit := len(buf)
		if !eof {
			limit -= maxOld
		}
		i := 0
		for i < limit {
			k := bytes.IndexByte(buf[i:limit], '/')
			if k < 0 {
				k = limit - i
			}
			if _, err := w.Write(buf[i : i+k]); err != nil {
				return err
			}
			if i += k; i == limit {
				break
			}
			n := 1
			out := buf[i : i+1]
			for _, p := range ps {
				if bytes.HasPrefix(buf[i:], p.old) {
					n, out = len(p.old), p.new
					break
				}
			}
			if _, err := w.Write(out); err != nil {
				return err
			}
			i += n
		}
		buf = buf[:copy(buf, buf[i:])]
	}
	return nil
}

type leaf struct {
	path         string
	digest       Digest
	isExecutable bool
	target       string // symlinks only
}

// makeStub creates l as an empty regular file with its final mode and binds its digest
// with the casfs.ari_size xattr. An existing entry at l.path is replaced.
func makeStub(l leaf, umask uint32, setXattr func(path, attr string, data []byte) error, mtime *time.Time) error {
	perm := uint32(0o644)
	if l.isExecutable {
		perm = 0o755
	}
	err := sysMknodReg(l.path, perm)
	if errors.Is(err, os.ErrExist) {
		if err := os.RemoveAll(l.path); err != nil {
			return err
		}
		err = sysMknodReg(l.path, perm)
	}
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", l.path, err)
	}
	if perm&umask != 0 {
		if err := os.Chmod(l.path, os.FileMode(perm)); err != nil {
			os.Remove(l.path)
			return err
		}
	}
	ari := fmt.Appendf(nil, "rbe:%s:%d:%d", l.digest.Hash, l.digest.SizeBytes, l.digest.SizeBytes)
	if err := setXattr(l.path, CasfsARISizeXattr, ari); err != nil {
		os.Remove(l.path) // don't leave an empty file that looks like real content
		return fmt.Errorf("failed to set %s on %s: %w", CasfsARISizeXattr, l.path, err)
	}
	return clamp(l.path, mtime)
}

func makeSymlink(l leaf, mtime *time.Time) error {
	if err := os.Symlink(l.target, l.path); err != nil {
		if err := os.RemoveAll(l.path); err != nil {
			return err
		}
		if err := os.Symlink(l.target, l.path); err != nil {
			return err
		}
	}
	return clamp(l.path, mtime)
}

// clamp sets the mtime of p, without following symlinks, if mtime is non-nil.
func clamp(p string, mtime *time.Time) error {
	if mtime == nil {
		return nil
	}
	if err := sysLutimesNano(p, *mtime); err != nil {
		return fmt.Errorf("failed to clamp mtime on %s: %w", p, err)
	}
	return nil
}

// makeDir creates directory d, whose parent exists, replacing any non-directory there.
func makeDir(d string) error {
	err := os.Mkdir(d, 0o755)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	if fi, err := os.Lstat(d); err != nil || fi.IsDir() {
		return err
	}
	if err := os.RemoveAll(d); err != nil {
		return err
	}
	return os.Mkdir(d, 0o755)
}

// runChunked calls fn for every index in [0, n) on up to workers goroutines, each
// claiming chunk consecutive indices at a time.
func runChunked(ctx context.Context, workers, chunk, n int, fn func(i int) error) error {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(workers)
	for start := 0; start < n && ctx.Err() == nil; start += chunk {
		g.Go(func() error {
			for i := start; i < min(start+chunk, n); i++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := fn(i); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return g.Wait()
}

// Materialize creates tree under destDir: files as empty casfs stubs carrying their
// digest in the casfs.ari_size xattr (or, if selected by opts.DirectDownload, with
// their contents), plus symlinks and directories. Entries already at those paths are
// replaced; other entries in destDir are left alone.
func Materialize(ctx context.Context, destDir string, tree *Tree, opts MaterializeOptions) error {
	if err := tree.ValidateWithOptions(ValidateOptions{AllowExternalSymlinks: opts.AllowExternalSymlinks}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = DefaultMaterializeWorkers
	}
	setXattr := opts.SetXattr
	if setXattr == nil {
		setXattr = sysSetxattr
	}

	destDir = filepath.Clean(destDir)
	nDirs, nFiles, nSyms := tree.Counts()
	dirs := make([]string, 0, nDirs+1)
	var levels [][]string // levels[i] holds the directories i levels below destDir.
	stubs := make([]leaf, 0, nFiles)
	syms := make([]leaf, 0, nSyms)
	var downloads []DownloadFile
	relocations, err := opts.Relocations(tree)
	if err != nil {
		return err
	}
	var relocate map[string]bool // Relocation.Files, if relocating
	var relocated []string       // their absolute paths
	if len(relocations) > 0 {
		relocate = make(map[string]bool, len(tree.Relocation.Files))
		for _, rel := range tree.Relocation.Files {
			relocate[rel] = true
		}
	}
	var collect func(abs, rel string, depth int, d Directory)
	collect = func(abs, rel string, depth int, d Directory) {
		dirs = append(dirs, abs)
		if depth == len(levels) {
			levels = append(levels, nil)
		}
		levels[depth] = append(levels[depth], abs)
		for _, f := range d.Files {
			if opts.DirectDownload != nil || relocate != nil {
				fileRel := joinRel(rel, f.Name)
				if relocate[fileRel] {
					relocated = append(relocated, filepath.Join(abs, f.Name))
				}
				if relocate[fileRel] || (opts.DirectDownload != nil && opts.DirectDownload(fileRel, f)) {
					downloads = append(downloads, DownloadFile{RelPath: fileRel, Digest: f.Digest, IsExecutable: f.IsExecutable})
					continue
				}
			}
			stubs = append(stubs, leaf{path: filepath.Join(abs, f.Name), digest: f.Digest, isExecutable: f.IsExecutable})
		}
		for _, s := range d.Symlinks {
			syms = append(syms, leaf{path: filepath.Join(abs, s.Name), target: relocateTarget(s.Target, relocations)})
		}
		for _, sub := range d.Directories {
			collect(filepath.Join(abs, sub.Name), joinRel(rel, sub.Name), depth+1, sub)
		}
	}
	collect(destDir, "", 0, tree.Root)
	if len(downloads) > 0 && opts.Download == nil {
		return errors.New("MaterializeOptions.Download is required when DirectDownload selects files")
	}

	// Create directories one depth level at a time; every parent exists once the level
	// above it is done, so each level can be created in parallel.
	if fi, err := os.Lstat(destDir); err == nil && !fi.IsDir() {
		if err := os.Remove(destDir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	for _, level := range levels[1:] {
		chunk := max(1, min(leafChunk, len(level)/(workers*2)))
		if err := runChunked(ctx, workers, chunk, len(level), func(i int) error { return makeDir(level[i]) }); err != nil {
			return err
		}
	}

	// Stubs, symlinks, and downloaded files occupy disjoint paths under directories
	// that now all exist. Overlap local stub/symlink stamping with network downloads
	// and inline relocation.
	umask := currentUmask()
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		if err := runChunked(gctx, workers, leafChunk, len(stubs), func(i int) error {
			return makeStub(stubs[i], umask, setXattr, opts.ClampMtime)
		}); err != nil {
			return err
		}
		return runChunked(gctx, workers, leafChunk, len(syms), func(i int) error {
			return makeSymlink(syms[i], opts.ClampMtime)
		})
	})
	if len(downloads) > 0 {
		g.Go(func() error {
			if err := opts.Download(gctx, destDir, downloads); err != nil {
				return err
			}
			if len(relocated) > 0 {
				if err := runChunked(gctx, workers, 16, len(relocated), func(i int) error { return relocateFile(relocated[i], relocations) }); err != nil {
					return err
				}
			}
			if opts.ClampMtime == nil {
				return nil
			}
			return runChunked(gctx, workers, leafChunk, len(downloads), func(i int) error {
				return clamp(filepath.Join(destDir, filepath.FromSlash(downloads[i].RelPath)), opts.ClampMtime)
			})
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if opts.ClampMtime == nil {
		return nil
	}

	// Clamp directories after every child exists. Setting a directory's times does
	// not change its parent's mtime, so the order does not matter.
	return runChunked(ctx, workers, leafChunk, len(dirs), func(i int) error { return clamp(dirs[i], opts.ClampMtime) })
}
