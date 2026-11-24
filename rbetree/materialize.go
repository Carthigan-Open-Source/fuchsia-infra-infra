// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	var collect func(abs, rel string, depth int, d Directory)
	collect = func(abs, rel string, depth int, d Directory) {
		dirs = append(dirs, abs)
		if depth == len(levels) {
			levels = append(levels, nil)
		}
		levels[depth] = append(levels[depth], abs)
		for _, f := range d.Files {
			if opts.DirectDownload != nil {
				if fileRel := joinRel(rel, f.Name); opts.DirectDownload(fileRel, f) {
					downloads = append(downloads, DownloadFile{RelPath: fileRel, Digest: f.Digest, IsExecutable: f.IsExecutable})
					continue
				}
			}
			stubs = append(stubs, leaf{path: filepath.Join(abs, f.Name), digest: f.Digest, isExecutable: f.IsExecutable})
		}
		for _, s := range d.Symlinks {
			syms = append(syms, leaf{path: filepath.Join(abs, s.Name), target: s.Target})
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
		if err := runChunked(ctx, workers, 1, len(level), func(i int) error { return makeDir(level[i]) }); err != nil {
			return err
		}
	}

	umask := currentUmask()
	if err := runChunked(ctx, workers, leafChunk, len(stubs), func(i int) error {
		return makeStub(stubs[i], umask, setXattr, opts.ClampMtime)
	}); err != nil {
		return err
	}
	if err := runChunked(ctx, workers, leafChunk, len(syms), func(i int) error {
		return makeSymlink(syms[i], opts.ClampMtime)
	}); err != nil {
		return err
	}
	if len(downloads) > 0 {
		if err := opts.Download(ctx, destDir, downloads); err != nil {
			return err
		}
	}
	if opts.ClampMtime == nil {
		return nil
	}

	// Clamp downloaded files and then directories, after every child exists. Setting a
	// directory's times does not change its parent's mtime, so the order does not matter.
	paths := make([]string, 0, len(downloads)+len(dirs))
	for _, f := range downloads {
		paths = append(paths, filepath.Join(destDir, filepath.FromSlash(f.RelPath)))
	}
	paths = append(paths, dirs...)
	return runChunked(ctx, workers, leafChunk, len(paths), func(i int) error { return clamp(paths[i], opts.ClampMtime) })
}
