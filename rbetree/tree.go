// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/klauspost/compress/zstd"
)

const (
	// CasfsARISizeXattr binds an empty casfs file inode to a lazy RBE CAS blob
	// formatted as "rbe:<sha256>:<size>:<size>".
	CasfsARISizeXattr = "casfs.ari_size"

	// CasfsRBEARIHashXattr is the read-only extended attribute exposed by casfs on
	// cas_type_ari inodes containing the 64-character lowercase hex SHA-256 digest.
	CasfsRBEARIHashXattr = "casfs.rbe_ari_hash"

	// ReproxySHA256Xattr is the user extended attribute written by Fuchsia's
	// build/rbe/remote_action.py ("<sha256>/<size_bytes>") and read by reproxy.
	ReproxySHA256Xattr = "user.fuchsia.rbe.digests.sha256"

	// maxDecompressedTreeBytes caps decompressed Tree JSON payloads (256 MiB).
	maxDecompressedTreeBytes = 256 << 20

	maxSymlinkHops = 40
)

var zstdMagic = [4]byte{0x28, 0xb5, 0x2f, 0xfd}

// Digest represents a REAPI v2 content digest. Field names match jiri's RBEDigest
// JSON serialization ("Hash", "SizeBytes").
type Digest struct {
	Hash      string
	SizeBytes int64
}

// String formats the digest as "<hash>/<size_bytes>".
func (d Digest) String() string {
	return fmt.Sprintf("%s/%d", d.Hash, d.SizeBytes)
}

// ParseDigest parses a "<sha256>/<size_bytes>" string.
func ParseDigest(raw string) (Digest, error) {
	hash, sizeStr, ok := strings.Cut(strings.TrimSpace(raw), "/")
	if !ok {
		return Digest{}, fmt.Errorf("invalid digest %q: want <sha256>/<size_bytes>", raw)
	}
	sz, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil {
		return Digest{}, fmt.Errorf("invalid digest size in %q: %w", raw, err)
	}
	d := Digest{Hash: hash, SizeBytes: sz}
	return d, d.Validate()
}

// Validate checks that d.Hash is a 64-character lowercase hex SHA-256 digest
// and d.SizeBytes is non-negative.
func (d Digest) Validate() error {
	if len(d.Hash) != 64 || strings.Trim(d.Hash, "0123456789abcdef") != "" {
		return fmt.Errorf("invalid digest hash %q: want 64 lowercase hex chars", d.Hash)
	}
	if d.SizeBytes < 0 {
		return fmt.Errorf("invalid negative digest size %d for %s", d.SizeBytes, d.Hash)
	}
	return nil
}

// DigestBytes computes the SHA-256 Digest of in-memory data.
func DigestBytes(data []byte) Digest {
	sum := sha256.Sum256(data)
	return Digest{Hash: hex.EncodeToString(sum[:]), SizeBytes: int64(len(data))}
}

// DigestFile computes the SHA-256 Digest of path by streaming its contents.
func DigestFile(filePath string) (Digest, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return Digest{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return Digest{}, err
	}
	return Digest{Hash: hex.EncodeToString(h.Sum(nil)), SizeBytes: n}, nil
}

// FileNode represents a regular file inside a Directory.
type FileNode struct {
	Name         string `json:"name"`
	Digest       Digest `json:"digest"`
	IsExecutable bool   `json:"is_executable,omitempty"`
}

// SymlinkNode represents a symbolic link inside a Directory.
type SymlinkNode struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// Directory represents a directory node inside a Tree.
type Directory struct {
	Name        string        `json:"name,omitempty"`
	Files       []FileNode    `json:"files,omitempty"`
	Directories []Directory   `json:"directories,omitempty"`
	Symlinks    []SymlinkNode `json:"symlinks,omitempty"`
}

// Tree is a directory tree manifest. Its JSON encoding is the RBETree v1 schema that
// jiri writes for prebuilt packages, so either tool can read trees written by the other.
type Tree struct {
	Root Directory `json:"root"`

	// Relocation, if set, records the absolute paths the tree embeds, so that
	// Materialize can move them to where the tree is materialized.
	Relocation *Relocation `json:"relocation,omitempty"`
}

// Relocation lists where a tree embeds the absolute paths of the host it was
// captured on.
type Relocation struct {
	// Vars maps names, which are opaque labels agreed on by producer and consumer,
	// to the absolute paths on the producer that Files and symlink targets may contain.
	Vars map[string]string `json:"vars"`
	// Files lists the slash-separated relative paths of the regular files whose
	// contents contain any of the Vars paths.
	Files []string `json:"files,omitempty"`
}

// ValidateRelocationVar checks that name can name a relocation variable (non-empty,
// without '=') and that value is an absolute, clean slash-separated path.
func ValidateRelocationVar(name, value string) error {
	if name == "" || strings.Contains(name, "=") {
		return fmt.Errorf("invalid relocation variable name %q: must be non-empty, without '='", name)
	}
	if !path.IsAbs(value) || path.Clean(value) != value {
		return fmt.Errorf("invalid relocation variable %s=%q: want an absolute, clean path", name, value)
	}
	return nil
}

// ValidateOptions configures Tree validation.
type ValidateOptions struct {
	// AllowExternalSymlinks permits absolute symlink targets and relative targets that
	// resolve outside the tree root, such as "../../src/..." in a build output
	// directory. By default every symlink, followed through other symlinks in the
	// tree, must resolve to an entry of the tree.
	AllowExternalSymlinks bool
}

// Validate checks t with the default (confined symlink) options.
func (t *Tree) Validate() error {
	return t.ValidateWithOptions(ValidateOptions{})
}

// ValidateWithOptions checks that every entry name is a single path component and
// unique in its directory, every digest is well formed, Relocation (if any) lists
// files of the tree, and, unless opts.AllowExternalSymlinks is set, that symlinks
// resolve to entries of the tree.
func (t *Tree) ValidateWithOptions(opts ValidateOptions) error {
	if t == nil {
		return fmt.Errorf("tree is nil")
	}
	if t.Root.Name != "" {
		return fmt.Errorf("invalid root directory name %q: must be empty", t.Root.Name)
	}
	symlinks := make(map[string]string)
	entries := map[string]bool{"": true} // files and directories, for confinement
	var order []string
	var files map[string]bool // regular files, to check Relocation.Files
	if r := t.Relocation; r != nil {
		for name, value := range r.Vars {
			if err := ValidateRelocationVar(name, value); err != nil {
				return err
			}
		}
		files = make(map[string]bool, len(r.Files))
	}
	var walk func(rel string, dir Directory) error
	walk = func(rel string, dir Directory) error {
		seen := make(map[string]bool, len(dir.Files)+len(dir.Symlinks)+len(dir.Directories))
		add := func(name string) error {
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
				return fmt.Errorf("invalid tree entry name %q in %q", name, rel)
			}
			if seen[name] {
				return fmt.Errorf("duplicate tree entry %q in %q", name, rel)
			}
			seen[name] = true
			return nil
		}
		for _, f := range dir.Files {
			if err := add(f.Name); err != nil {
				return err
			}
			if err := f.Digest.Validate(); err != nil {
				return fmt.Errorf("invalid file digest for %q: %w", joinRel(rel, f.Name), err)
			}
			if !opts.AllowExternalSymlinks {
				entries[joinRel(rel, f.Name)] = true
			}
			if files != nil {
				files[joinRel(rel, f.Name)] = true
			}
		}
		for _, s := range dir.Symlinks {
			if err := add(s.Name); err != nil {
				return err
			}
			if s.Target == "" || strings.ContainsRune(s.Target, '\x00') {
				return fmt.Errorf("invalid symlink target %q for %q", s.Target, joinRel(rel, s.Name))
			}
			symlinks[joinRel(rel, s.Name)] = s.Target
			order = append(order, joinRel(rel, s.Name))
		}
		for _, sub := range dir.Directories {
			if err := add(sub.Name); err != nil {
				return err
			}
			if !opts.AllowExternalSymlinks {
				entries[joinRel(rel, sub.Name)] = true
			}
			if err := walk(joinRel(rel, sub.Name), sub); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("", t.Root); err != nil {
		return err
	}
	if t.Relocation != nil {
		for _, rel := range t.Relocation.Files {
			if !files[rel] {
				return fmt.Errorf("invalid relocation: %q is not a file of the tree", rel)
			}
		}
	}
	if opts.AllowExternalSymlinks {
		return nil
	}
	for _, rel := range order {
		if err := checkSymlinkConfined(rel, symlinks, entries); err != nil {
			return err
		}
	}
	return nil
}

// joinRel joins a slash-separated relative directory ("" for the root) and a name.
func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func isAbsTarget(target string) bool {
	return filepath.IsAbs(target) || strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\")
}

func splitTarget(target string) []string {
	return slices.DeleteFunc(strings.FieldsFunc(target, func(r rune) bool { return r == '/' || r == '\\' }),
		func(s string) bool { return s == "." })
}

// checkSymlinkConfined resolves the symlink at rel component by component, following
// symlinks inside the tree, and fails if it leaves the root or reaches a path that is
// not in the tree.
func checkSymlinkConfined(rel string, symlinks map[string]string, entries map[string]bool) error {
	target := symlinks[rel]
	if isAbsTarget(target) {
		return fmt.Errorf("symlink %q has absolute target %q", rel, target)
	}
	cur := path.Dir(rel)
	if cur == "." {
		cur = ""
	}
	queue := splitTarget(target)
	for hops := 1; len(queue) > 0; {
		comp := queue[0]
		queue = queue[1:]
		if comp == ".." {
			if cur == "" {
				return fmt.Errorf("symlink %q target %q escapes destination directory", rel, target)
			}
			if cur = path.Dir(cur); cur == "." {
				cur = ""
			}
			continue
		}
		next := joinRel(cur, comp)
		if nextTarget, ok := symlinks[next]; ok {
			if hops++; hops > maxSymlinkHops {
				return fmt.Errorf("symlink %q target %q exceeds %d hops or contains a cycle", rel, target, maxSymlinkHops)
			}
			if isAbsTarget(nextTarget) {
				return fmt.Errorf("symlink %q resolves to absolute target %q", rel, nextTarget)
			}
			queue = append(splitTarget(nextTarget), queue...)
			continue
		}
		if !entries[next] {
			return fmt.Errorf("symlink %q target %q does not resolve to an entry of the tree", rel, target)
		}
		cur = next
	}
	return nil
}

// Counts returns the number of directories (excluding root), regular files, and symlinks in t.
func (t *Tree) Counts() (dirs, files, symlinks int) {
	var walk func(d Directory)
	walk = func(d Directory) {
		files += len(d.Files)
		symlinks += len(d.Symlinks)
		dirs += len(d.Directories)
		for _, sub := range d.Directories {
			walk(sub)
		}
	}
	walk(t.Root)
	return dirs, files, symlinks
}

var getZstdEncoder = sync.OnceValues(func() (*zstd.Encoder, error) {
	return zstd.NewWriter(nil)
})

// MarshalTree serializes t as deterministic JSON, optionally compressed with zstd.
func MarshalTree(t *Tree, compressZstd bool) ([]byte, error) {
	raw, err := json.Marshal(t)
	if err != nil || !compressZstd {
		return raw, err
	}
	enc, err := getZstdEncoder()
	if err != nil {
		return nil, err
	}
	return enc.EncodeAll(raw, make([]byte, 0, len(raw)/4)), nil
}

// UnmarshalTree decodes a raw JSON or zstd-compressed Tree and validates it with opts.
func UnmarshalTree(data []byte, opts ValidateOptions) (*Tree, error) {
	if len(data) >= 4 && [4]byte(data[:4]) == zstdMagic {
		dec, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderMaxMemory(maxDecompressedTreeBytes))
		if err != nil {
			return nil, err
		}
		defer dec.Close()
		if data, err = io.ReadAll(io.LimitReader(dec, maxDecompressedTreeBytes+1)); err != nil {
			return nil, fmt.Errorf("failed to decompress zstd tree payload: %w", err)
		}
	}
	if len(data) > maxDecompressedTreeBytes {
		return nil, fmt.Errorf("tree JSON payload exceeds %d bytes", maxDecompressedTreeBytes)
	}
	var raw struct {
		Root       *Directory  `json:"root"`
		Relocation *Relocation `json:"relocation"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.Root == nil {
		return nil, fmt.Errorf("invalid tree JSON: missing \"root\"")
	}
	t := &Tree{Root: *raw.Root, Relocation: raw.Relocation}
	if err := t.ValidateWithOptions(opts); err != nil {
		return nil, err
	}
	return t, nil
}

// PathMatcher returns a predicate over slash-separated tree-relative paths. A path
// matches a pattern if it equals the pattern or lies under it, or if path.Match
// matches it: against the base name for patterns without a slash, else the whole path.
func PathMatcher(patterns []string) func(relSlash string) bool {
	type pattern struct {
		pat, dirPrefix string
		suffix         string // for "*<literal>" base-name patterns, the literal
		isGlob, isBase bool
	}
	var pats []pattern
	for _, p := range patterns {
		p = strings.Trim(strings.TrimPrefix(strings.TrimSpace(filepath.ToSlash(p)), "./"), "/")
		if p == "" || p == "." {
			continue
		}
		p = path.Clean(p)
		pt := pattern{pat: p, dirPrefix: p + "/", isGlob: strings.ContainsAny(p, `*?[\`), isBase: !strings.Contains(p, "/")}
		if rest, ok := strings.CutPrefix(p, "*"); ok && pt.isBase && !strings.ContainsAny(rest, `*?[\`) {
			pt.suffix = rest
		}
		pats = append(pats, pt)
	}
	return func(relSlash string) bool {
		base := relSlash[strings.LastIndexByte(relSlash, '/')+1:]
		for _, p := range pats {
			var ok bool
			switch {
			case relSlash == p.pat || strings.HasPrefix(relSlash, p.dirPrefix):
				ok = true
			case !p.isGlob:
				ok = p.isBase && base == p.pat
			case p.suffix != "" || p.pat == "*":
				ok = strings.HasSuffix(base, p.suffix) // the common "*.ext" case, without path.Match
			case p.isBase:
				ok, _ = path.Match(p.pat, base)
			default:
				ok, _ = path.Match(p.pat, relSlash)
			}
			if ok {
				return true
			}
		}
		return false
	}
}

// BuildOptions configures how BuildTree scans a local directory into a Tree.
type BuildOptions struct {
	// Excludes lists PathMatcher patterns (for example "gen/build/bazel/output_base"
	// or ".ninja_lock") to omit from the snapshot.
	Excludes []string

	// AllowExternalSymlinks permits symlinks that leave rootDir (see ValidateOptions).
	AllowExternalSymlinks bool

	// TrustReproxyXattr records regular files carrying a valid ReproxySHA256Xattr
	// ("<sha256>/<size_bytes>") whose size matches stat.Size() without hashing
	// their contents. Unlike casfs kernel xattrs, Linux does not clear user.*
	// xattrs on in-place overwrites, so enable this only on clean build outputs
	// where files are not modified in place after remote_action.py writes them,
	// and where every RBE output was downloaded (no text download stubs).
	TrustReproxyXattr bool

	// RelocationVars, if not empty, makes BuildTree record a Relocation with these
	// Vars. Its Files are the files that BuildTree hashes (rather than resolving
	// from xattrs) that have no NUL byte in their first 32 KiB and contain any of
	// the paths. Hashed files that contain a path but look binary are reported in
	// BuildResult.RelocationSkipped. Files whose
	// digest comes from an xattr are not read, so they are neither listed nor reported.
	RelocationVars map[string]string

	// RelocatableExcludes lists PathMatcher patterns of files not to search for
	// RelocationVars paths.
	RelocatableExcludes []string

	// Workers sets the concurrency for walking and hashing. Values <= 0 default to
	// min(32, max(8, runtime.NumCPU())).
	Workers int

	// GetXattr overrides extended attribute reads (for tests). Must be safe for
	// concurrent calls.
	GetXattr func(path, attr string) ([]byte, error)
}

const (
	textSniffBytes  = 32 << 10
	hashReadBufSize = 256 << 10
)

// BuildResult holds the Tree built by BuildTree and where each file digest came from.
type BuildResult struct {
	Tree *Tree
	// LocalFiles maps digests computed by hashing local file contents to a representative path.
	LocalFiles map[Digest]string
	// VirtualStubs maps digests read from xattrs, without opening the file, to a
	// representative path.
	VirtualStubs map[Digest]string
	// RelocationSkipped lists, sorted by path, the files that contain a
	// BuildOptions.RelocationVars path but are not in the Relocation's Files
	// because they look binary.
	RelocationSkipped []RelocationSkip
}

// RelocationSkip is a file that contains a relocation path but won't be relocated.
type RelocationSkip struct {
	Path   string `json:"path"`   // slash-separated, relative to the tree root
	Reason string `json:"reason"` // "binary" (a NUL byte in the first 32 KiB)
}

// readStubDigest returns the RBE digest recorded in a file's xattrs, if any.
func readStubDigest(fullPath string, statSize int64, trustReproxy bool, getXattr func(path, attr string) ([]byte, error)) (Digest, bool) {
	if raw, err := getXattr(fullPath, CasfsRBEARIHashXattr); err == nil {
		d := Digest{Hash: strings.TrimRight(strings.TrimSpace(string(raw)), "\x00"), SizeBytes: statSize}
		if d.Validate() == nil {
			return d, true
		}
	}
	if raw, err := getXattr(fullPath, CasfsARISizeXattr); err == nil {
		rest, ok := strings.CutPrefix(strings.TrimRight(strings.TrimSpace(string(raw)), "\x00"), "rbe:")
		parts := strings.Split(rest, ":")
		if ok && len(parts) >= 2 && len(parts) <= 3 && (len(parts) < 3 || parts[2] == parts[1]) {
			sz, err := strconv.ParseInt(parts[1], 10, 64)
			d := Digest{Hash: parts[0], SizeBytes: sz}
			if err == nil && d.Validate() == nil {
				return d, true
			}
		}
	}
	if trustReproxy {
		if raw, err := getXattr(fullPath, ReproxySHA256Xattr); err == nil {
			d, err := ParseDigest(strings.TrimRight(strings.TrimSpace(string(raw)), "\x00"))
			if err == nil && d.SizeBytes == statSize {
				return d, true
			}
		}
	}
	return Digest{}, false
}

// scanWriter records whether the bytes written to it contain any of needles, and
// whether their first 32 KiB contain a NUL byte.
type scanWriter struct {
	needles       [][]byte
	tail          []byte // up to keep bytes from previous writes
	seam          []byte // scratch buffer of size <= 2*keep for boundary checks
	keep          int    // maxNeedle-1
	n             int64
	found, binary bool
}

func newScanWriter(needles [][]byte) *scanWriter {
	w := &scanWriter{needles: needles}
	for _, n := range needles {
		w.keep = max(w.keep, len(n)-1)
	}
	return w
}

func (w *scanWriter) Write(p []byte) (int, error) {
	if w.n < textSniffBytes && bytes.IndexByte(p[:min(int64(len(p)), textSniffBytes-w.n)], 0) >= 0 {
		w.binary = true
	}
	w.n += int64(len(p))
	if !w.found && len(p) > 0 {
		if len(w.tail) > 0 {
			w.seam = append(w.seam[:0], w.tail...)
			w.seam = append(w.seam, p[:min(len(p), w.keep)]...)
			w.found = slices.ContainsFunc(w.needles, func(n []byte) bool { return bytes.Contains(w.seam, n) })
		}
		if !w.found {
			w.found = slices.ContainsFunc(w.needles, func(n []byte) bool { return bytes.Contains(p, n) })
		}
		if !w.found && w.keep > 0 {
			if len(p) >= w.keep {
				w.tail = append(w.tail[:0], p[len(p)-w.keep:]...)
			} else {
				w.tail = append(w.tail, p...)
				if len(w.tail) > w.keep {
					w.tail = w.tail[:copy(w.tail, w.tail[len(w.tail)-w.keep:])]
				}
			}
		}
	}
	return len(p), nil
}

// digestAndScanBuf hashes the file at p using h and buf, and when needles is non-empty
// scans its contents for needles and early NUL bytes.
func digestAndScanBuf(p string, needles [][]byte, h hash.Hash, buf []byte) (Digest, *scanWriter, error) {
	f, err := os.Open(p)
	if err != nil {
		return Digest{}, nil, err
	}
	defer f.Close()
	h.Reset()
	var scan *scanWriter
	if len(needles) > 0 {
		scan = newScanWriter(needles)
	}
	var total int64
	for {
		n, readErr := f.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			total += int64(n)
			_, _ = h.Write(chunk)
			if scan != nil {
				_, _ = scan.Write(chunk)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return Digest{}, nil, readErr
		}
	}
	var sum [sha256.Size]byte
	return Digest{Hash: hex.EncodeToString(h.Sum(sum[:0])), SizeBytes: total}, scan, nil
}

func defaultBuildWorkers(n int) int {
	if n > 0 {
		return n
	}
	return min(32, max(8, runtime.NumCPU()))
}

// BuildTree walks rootDir and builds a deterministic Tree. On a casfs mount, files
// that casfs has not hydrated (such as virtualized RBE outputs) are recorded from
// their casfs.rbe_ari_hash / casfs.ari_size xattrs without reading their contents.
func BuildTree(rootDir string, opts BuildOptions) (*BuildResult, error) {
	getXattr := opts.GetXattr
	if getXattr == nil {
		getXattr = sysGetxattr
	}
	workers := defaultBuildWorkers(opts.Workers)
	excluded := PathMatcher(opts.Excludes)
	var needles [][]byte
	for _, value := range opts.RelocationVars {
		needles = append(needles, []byte(value))
	}
	notScanned := PathMatcher(opts.RelocatableExcludes)

	type hashTask struct {
		path          string
		size          int64
		scan          bool
		digest        Digest
		found, binary bool
	}
	type fileWork struct {
		name     string
		fullPath string
		rel      string
		size     int64
		isExec   bool
		isStub   bool
		digest   Digest
		inoKey   inodeKey
		linked   bool
		scan     bool
		task     *hashTask
	}
	type dirNode struct {
		name     string
		absDir   string
		rel      string
		files    []fileWork
		symlinks []SymlinkNode
		children []*dirNode
	}

	// Phase 1: walk directories in parallel, keeping each directory's entries in
	// os.ReadDir's sorted order.
	rootNode := &dirNode{absDir: filepath.Clean(rootDir)}
	var (
		mu      sync.Mutex
		cond    = sync.NewCond(&mu)
		queue   = []*dirNode{rootNode}
		pending = 1
		walkErr error
	)
	var walkWG sync.WaitGroup
	for range workers {
		walkWG.Add(1)
		go func() {
			defer walkWG.Done()
			for {
				mu.Lock()
				for len(queue) == 0 && pending > 0 && walkErr == nil {
					cond.Wait()
				}
				if walkErr != nil || (len(queue) == 0 && pending == 0) {
					mu.Unlock()
					return
				}
				n := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				mu.Unlock()

				entries, err := os.ReadDir(n.absDir) // sorted by name
				if err != nil {
					mu.Lock()
					if walkErr == nil {
						walkErr = err
					}
					cond.Broadcast()
					mu.Unlock()
					return
				}
				var subDirs []*dirNode
				for _, entry := range entries {
					name := entry.Name()
					entryRel := joinRel(n.rel, name)
					if excluded(entryRel) {
						continue
					}
					fullPath := filepath.Join(n.absDir, name)
					info, err := entry.Info()
					if err != nil {
						mu.Lock()
						if walkErr == nil {
							walkErr = err
						}
						cond.Broadcast()
						mu.Unlock()
						return
					}
					switch mode := info.Mode(); {
					case mode&os.ModeSymlink != 0:
						target, err := os.Readlink(fullPath)
						if err != nil {
							mu.Lock()
							if walkErr == nil {
								walkErr = err
							}
							cond.Broadcast()
							mu.Unlock()
							return
						}
						n.symlinks = append(n.symlinks, SymlinkNode{Name: name, Target: target})
					case mode.IsDir():
						child := &dirNode{name: name, absDir: fullPath, rel: entryRel}
						n.children = append(n.children, child)
						subDirs = append(subDirs, child)
					case mode.IsRegular():
						d, ok := readStubDigest(fullPath, info.Size(), opts.TrustReproxyXattr, getXattr)
						if ok {
							n.files = append(n.files, fileWork{
								name: name, fullPath: fullPath, rel: entryRel,
								isExec: mode&0o111 != 0, isStub: true, digest: d,
							})
						} else {
							key, linked := hardlinkKey(info)
							n.files = append(n.files, fileWork{
								name: name, fullPath: fullPath, rel: entryRel, size: info.Size(),
								isExec: mode&0o111 != 0, inoKey: key, linked: linked,
								scan: len(needles) > 0 && !notScanned(entryRel),
							})
						}
					}
				}
				mu.Lock()
				if len(subDirs) > 0 {
					queue = append(queue, subDirs...)
				}
				pending += len(subDirs) - 1
				if pending == 0 || len(subDirs) > 1 {
					cond.Broadcast()
				} else if len(subDirs) == 1 {
					cond.Signal()
				}
				mu.Unlock()
			}
		}()
	}
	walkWG.Wait()
	if walkErr != nil {
		return nil, walkErr
	}

	// Phase 2: deduplicate hardlinks and hash/scan unique local files in parallel,
	// scheduling largest files first to avoid single-file tail stragglers.
	byInode := map[inodeKey]*hashTask{}
	var tasks []*hashTask
	var collect func(n *dirNode)
	collect = func(n *dirNode) {
		for i := range n.files {
			fw := &n.files[i]
			if fw.isStub {
				continue
			}
			if fw.linked {
				if t, ok := byInode[fw.inoKey]; ok {
					t.scan = t.scan || fw.scan
					fw.task = t
					continue
				}
			}
			t := &hashTask{path: fw.fullPath, size: fw.size, scan: fw.scan}
			if fw.linked {
				byInode[fw.inoKey] = t
			}
			fw.task = t
			tasks = append(tasks, t)
		}
		for _, child := range n.children {
			collect(child)
		}
	}
	collect(rootNode)

	if len(tasks) > 0 {
		slices.SortFunc(tasks, func(a, b *hashTask) int { return cmp.Compare(b.size, a.size) })
		var (
			next    atomic.Int64
			errOnce sync.Once
			hashErr error
			failed  atomic.Bool
			hashWG  sync.WaitGroup
		)
		nw := min(workers, len(tasks))
		for range nw {
			hashWG.Add(1)
			go func() {
				defer hashWG.Done()
				h := sha256.New()
				buf := make([]byte, hashReadBufSize)
				for {
					if failed.Load() {
						return
					}
					i := int(next.Add(1) - 1)
					if i >= len(tasks) {
						return
					}
					t := tasks[i]
					var taskNeedles [][]byte
					if t.scan {
						taskNeedles = needles
					}
					d, sw, err := digestAndScanBuf(t.path, taskNeedles, h, buf)
					if err != nil {
						errOnce.Do(func() { hashErr = err })
						failed.Store(true)
						return
					}
					t.digest = d
					if sw != nil {
						t.found, t.binary = sw.found, sw.binary
					}
				}
			}()
		}
		hashWG.Wait()
		if hashErr != nil {
			return nil, hashErr
		}
	}

	// Phase 3: assemble the deterministic Tree and maps in exact os.ReadDir order.
	res := &BuildResult{LocalFiles: map[Digest]string{}, VirtualStubs: map[Digest]string{}}
	var relocFiles []string
	var assemble func(n *dirNode) Directory
	assemble = func(n *dirNode) Directory {
		dir := Directory{
			Name:     n.name,
			Symlinks: n.symlinks,
		}
		if len(n.files) > 0 {
			dir.Files = make([]FileNode, 0, len(n.files))
		}
		if len(n.children) > 0 {
			dir.Directories = make([]Directory, 0, len(n.children))
		}
		fi, ci := 0, 0
		for fi < len(n.files) || ci < len(n.children) {
			if ci == len(n.children) || (fi < len(n.files) && n.files[fi].name < n.children[ci].name) {
				fw := &n.files[fi]
				fi++
				var d Digest
				seenAt := res.VirtualStubs
				if fw.isStub {
					d = fw.digest
				} else {
					seenAt = res.LocalFiles
					d = fw.task.digest
					switch {
					case !fw.scan || !fw.task.found:
					case fw.task.binary:
						res.RelocationSkipped = append(res.RelocationSkipped, RelocationSkip{Path: fw.rel, Reason: "binary"})
					default:
						relocFiles = append(relocFiles, fw.rel)
					}
				}
				if _, dup := seenAt[d]; !dup {
					seenAt[d] = fw.fullPath
				}
				dir.Files = append(dir.Files, FileNode{Name: fw.name, Digest: d, IsExecutable: fw.isExec})
			} else {
				dir.Directories = append(dir.Directories, assemble(n.children[ci]))
				ci++
			}
		}
		return dir
	}

	root := assemble(rootNode)
	res.Tree = &Tree{Root: root}
	if len(needles) > 0 {
		res.Tree.Relocation = &Relocation{Vars: opts.RelocationVars, Files: relocFiles}
		slices.SortFunc(res.RelocationSkipped, func(a, b RelocationSkip) int { return strings.Compare(a.Path, b.Path) })
	}
	if err := res.Tree.ValidateWithOptions(ValidateOptions{AllowExternalSymlinks: opts.AllowExternalSymlinks}); err != nil {
		return nil, err
	}
	return res, nil
}
