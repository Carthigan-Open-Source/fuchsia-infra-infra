// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"cloud.google.com/go/storage"
	"go.chromium.org/luci/auth"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// ErrNotPublished is returned by TreeIndex.Lookup when no tree is published under the key.
var ErrNotPublished = errors.New("no tree is published under the key")

// ErrNoUsableTree is returned by FetchTreeByKey when no index has a usable tree for the key.
var ErrNoUsableTree = errors.New("no usable tree")

// maxKeyBytes keeps keys well under the 1024-byte GCS object name limit, leaving room for
// an index prefix.
const maxKeyBytes = 512

// IndexEntry is what a tree index records under a key: a tree's digest and the RBE
// instance whose CAS holds it.
type IndexEntry struct {
	TreeDigest  Digest
	RBEInstance string
}

// Validate checks that e has a valid digest and an RBE instance.
func (e IndexEntry) Validate() error {
	if err := e.TreeDigest.Validate(); err != nil {
		return err
	}
	if e.RBEInstance == "" {
		return errors.New("no RBE instance")
	}
	return nil
}

func (e IndexEntry) String() string { return e.TreeDigest.String() + " in " + e.RBEInstance }

// TreeIndex maps keys, such as a GI revision plus build configuration, to trees in RBE
// CAS, so a client can find a tree without already knowing its digest or instance.
//
// An index location is writable by one producer (CI, TBI, a developer team) and readable
// by everyone who trusts it. Readers that trust several producers look keys up in several
// indexes, in order of preference (see FetchTreeByKey).
type TreeIndex interface {
	// Publish records e under key and returns the entry it replaced, or the zero
	// IndexEntry if key wasn't published. If key already maps to e, Publish writes
	// nothing; otherwise the last writer wins.
	Publish(ctx context.Context, key string, e IndexEntry) (previous IndexEntry, err error)
	// Lookup returns the entry published under key, or ErrNotPublished.
	Lookup(ctx context.Context, key string) (IndexEntry, error)
	// List returns the published keys that start with keyPrefix, in lexical order.
	List(ctx context.Context, keyPrefix string) ([]string, error)
	// Close releases the index's resources.
	Close() error
	// String returns the index location, for messages.
	String() string
}

// IndexOptions configures OpenIndex.
type IndexOptions struct {
	Auth         auth.Options // LUCI auth defaults (optional)
	CredFile     string       // service account JSON key
	ActAsAccount string       // service account to impersonate
	GCSEndpoint  string       // GCS JSON API endpoint, for tests
	NoAuth       bool         // unauthenticated, for tests
}

// OpenIndex opens the tree index at location:
//
//   - gs://<bucket>[/<prefix>]: each key is a JSON object named <prefix>/<key>. Write access
//     is per producer through IAM on the bucket or a managed folder at <prefix>. GCS
//     requests use the same LUCI credentials as RBE CAS.
//   - file://<dir>: each key is a JSON file at <dir>/<key>, for tests and local use.
func OpenIndex(ctx context.Context, location string, opts IndexOptions) (TreeIndex, error) {
	u, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("invalid index location %q: %w", location, err)
	}
	switch u.Scheme {
	case "gs":
		if u.Host == "" {
			return nil, fmt.Errorf("invalid index location %q: no bucket", location)
		}
		var clientOpts []option.ClientOption
		if opts.NoAuth {
			clientOpts = append(clientOpts, option.WithoutAuthentication())
		} else {
			ts, err := newAuthenticator(ctx, opts.Auth, opts.CredFile, opts.ActAsAccount).TokenSource()
			if err != nil {
				return nil, err
			}
			clientOpts = append(clientOpts, option.WithTokenSource(ts))
		}
		if opts.GCSEndpoint != "" {
			clientOpts = append(clientOpts, option.WithEndpoint(opts.GCSEndpoint), storage.WithJSONReads())
		}
		client, err := storage.NewClient(ctx, clientOpts...)
		if err != nil {
			return nil, err
		}
		return &gcsIndex{client: client, bucket: u.Host, prefix: strings.Trim(u.Path, "/")}, nil
	case "file":
		if u.Host != "" || !filepath.IsAbs(u.Path) {
			return nil, fmt.Errorf("invalid index location %q: want file:///<absolute path>", location)
		}
		return &fileIndex{dir: u.Path}, nil
	default:
		return nil, fmt.Errorf("invalid index location %q: want gs://<bucket>[/<prefix>] or file:///<dir>", location)
	}
}

// ValidateKey checks that key can name an index entry: non-empty UTF-8 of at most 512
// bytes, without control characters or backslashes, made of '/'-separated segments that
// are neither empty, ".", nor "..".
func ValidateKey(key string) error {
	switch {
	case key == "":
		return errors.New("empty key")
	case len(key) > maxKeyBytes:
		return fmt.Errorf("key is %d bytes, more than %d", len(key), maxKeyBytes)
	case !utf8.ValidString(key):
		return fmt.Errorf("key %q is not valid UTF-8", key)
	case strings.ContainsFunc(key, func(r rune) bool { return unicode.IsControl(r) || r == '\\' }):
		return fmt.Errorf("key %q contains a control character or backslash", key)
	}
	for seg := range strings.SplitSeq(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("key %q has an empty, \".\" or \"..\" segment", key)
		}
	}
	return nil
}

// jsonEntry is the JSON encoding of an IndexEntry.
type jsonEntry struct {
	TreeDigest  string `json:"tree_digest"`
	RBEInstance string `json:"rbe_instance"`
}

func encodeEntry(e IndexEntry) ([]byte, error) {
	if err := e.Validate(); err != nil {
		return nil, fmt.Errorf("invalid index entry: %w", err)
	}
	raw, err := json.Marshal(jsonEntry{TreeDigest: e.TreeDigest.String(), RBEInstance: e.RBEInstance})
	return append(raw, '\n'), err
}

func decodeEntry(raw []byte) (IndexEntry, error) {
	var j jsonEntry
	if err := json.Unmarshal(raw, &j); err != nil {
		return IndexEntry{}, fmt.Errorf("invalid index entry: %w", err)
	}
	d, err := ParseDigest(j.TreeDigest)
	if err != nil {
		return IndexEntry{}, fmt.Errorf("invalid index entry: %w", err)
	}
	e := IndexEntry{TreeDigest: d, RBEInstance: j.RBEInstance}
	if err := e.Validate(); err != nil {
		return IndexEntry{}, fmt.Errorf("invalid index entry: %w", err)
	}
	return e, nil
}

// publish implements TreeIndex.Publish for idx: it looks key up, and writes the encoded
// e with write unless key already maps to e.
func publish(ctx context.Context, idx TreeIndex, key string, e IndexEntry, write func(raw []byte) error) (IndexEntry, error) {
	raw, err := encodeEntry(e)
	if err != nil {
		return IndexEntry{}, err
	}
	previous, err := idx.Lookup(ctx, key)
	if errors.Is(err, ErrNotPublished) {
		previous = IndexEntry{}
	} else if err != nil {
		return IndexEntry{}, err
	} else if previous == e {
		return previous, nil
	}
	return previous, write(raw)
}

type gcsIndex struct {
	client         *storage.Client
	bucket, prefix string
}

func (g *gcsIndex) object(key string) (*storage.ObjectHandle, error) {
	if err := ValidateKey(key); err != nil {
		return nil, err
	}
	return g.client.Bucket(g.bucket).Object(path.Join(g.prefix, key)), nil
}

func (g *gcsIndex) Publish(ctx context.Context, key string, e IndexEntry) (IndexEntry, error) {
	return publish(ctx, g, key, e, func(raw []byte) error {
		obj, err := g.object(key)
		if err != nil {
			return err
		}
		w := obj.NewWriter(ctx)
		w.ChunkSize = 0 // one request
		w.ContentType = "application/json"
		if _, err := w.Write(raw); err != nil {
			w.Close()
			return fmt.Errorf("%s: publishing %q: %w", g, key, err)
		}
		if err := w.Close(); err != nil {
			return fmt.Errorf("%s: publishing %q: %w", g, key, err)
		}
		return nil
	})
}

func (g *gcsIndex) Lookup(ctx context.Context, key string) (IndexEntry, error) {
	obj, err := g.object(key)
	if err != nil {
		return IndexEntry{}, err
	}
	r, err := obj.NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return IndexEntry{}, ErrNotPublished
	} else if err != nil {
		return IndexEntry{}, fmt.Errorf("%s: looking up %q: %w", g, key, err)
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, 4096))
	if err != nil {
		return IndexEntry{}, fmt.Errorf("%s: looking up %q: %w", g, key, err)
	}
	return decodeEntry(raw)
}

func (g *gcsIndex) List(ctx context.Context, keyPrefix string) ([]string, error) {
	base := g.prefix
	if base != "" {
		base += "/"
	}
	q := &storage.Query{Prefix: base + keyPrefix}
	if err := q.SetAttrSelection([]string{"Name"}); err != nil {
		return nil, err
	}
	var keys []string
	for it := g.client.Bucket(g.bucket).Objects(ctx, q); ; {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return keys, nil
		} else if err != nil {
			return nil, fmt.Errorf("%s: listing %q: %w", g, keyPrefix, err)
		}
		keys = append(keys, strings.TrimPrefix(attrs.Name, base))
	}
}

func (g *gcsIndex) Close() error { return g.client.Close() }

func (g *gcsIndex) String() string { return "gs://" + path.Join(g.bucket, g.prefix) }

type fileIndex struct {
	dir string
}

func (f *fileIndex) path(key string) (string, error) {
	if err := ValidateKey(key); err != nil {
		return "", err
	}
	return filepath.Join(f.dir, filepath.FromSlash(key)), nil
}

func (f *fileIndex) Publish(ctx context.Context, key string, e IndexEntry) (IndexEntry, error) {
	return publish(ctx, f, key, e, func(raw []byte) error {
		p, err := f.path(key)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if _, err := tmp.Write(raw); err != nil {
			tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), p)
	})
}

func (f *fileIndex) Lookup(_ context.Context, key string) (IndexEntry, error) {
	p, err := f.path(key)
	if err != nil {
		return IndexEntry{}, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return IndexEntry{}, ErrNotPublished
	} else if err != nil {
		return IndexEntry{}, err
	}
	return decodeEntry(raw)
}

func (f *fileIndex) List(_ context.Context, keyPrefix string) ([]string, error) {
	var keys []string
	err := filepath.WalkDir(f.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == f.dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(f.dir, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".tmp-") && strings.HasPrefix(key, keyPrefix) {
			keys = append(keys, key)
		}
		return nil
	})
	slices.Sort(keys)
	return keys, err
}

func (f *fileIndex) Close() error { return nil }

func (f *fileIndex) String() string { return "file://" + f.dir }

// CASOpener returns a CAS client for an RBE instance. FetchTreeByKey may call it several
// times with the same instance, so it should reuse clients.
type CASOpener func(ctx context.Context, instance string) (CASClient, error)

// FetchTreeByKey looks key up in each index in order and returns the first entry whose
// tree, read from the CAS of the entry's RBE instance, is valid under opts and has all
// its file blobs. skipped explains each index it passed over: key not published there,
// or a tree that failed either check. Errors reading an index or opening a CAS client
// (for example, permission denied) are returned rather than skipped.
func FetchTreeByKey(ctx context.Context, openCAS CASOpener, indexes []TreeIndex, key string, opts ValidateOptions) (entry IndexEntry, tree *Tree, skipped []error, err error) {
	if err := ValidateKey(key); err != nil {
		return IndexEntry{}, nil, nil, err
	}
	for _, idx := range indexes {
		e, err := idx.Lookup(ctx, key)
		if errors.Is(err, ErrNotPublished) {
			skipped = append(skipped, fmt.Errorf("%s: %w", idx, err))
			continue
		} else if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		cas, err := openCAS(ctx, e.RBEInstance)
		if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		blob, err := cas.ReadBlob(ctx, e.TreeDigest)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %w", idx, e, err))
			continue
		}
		tree, err := UnmarshalTree(blob, opts)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %w", idx, e, err))
			continue
		}
		missing, err := cas.MissingBlobs(ctx, fileDigests(tree))
		if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		if len(missing) > 0 {
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %d blobs are no longer in CAS", idx, e, len(missing)))
			continue
		}
		return e, tree, skipped, nil
	}
	return IndexEntry{}, nil, skipped, fmt.Errorf("%w for key %q: %w", ErrNoUsableTree, key, errors.Join(skipped...))
}

// FetchAndMaterializeByKey looks key up in each index in order and materializes
// the first valid tree whose blobs are all in CAS into destDir. When destDir is
// absent or empty, the CAS blob-presence check overlaps with Materialize; if
// any blob is missing, Materialize is canceled and destDir is restored to its
// original absent or empty state before trying the next index. When destDir
// already has entries, blob presence is verified before writing anything.
func FetchAndMaterializeByKey(ctx context.Context, openCAS CASOpener, indexes []TreeIndex, key, destDir string, opts MaterializeOptions) (entry IndexEntry, tree *Tree, skipped []error, err error) {
	if err := ValidateKey(key); err != nil {
		return IndexEntry{}, nil, nil, err
	}
	validate := ValidateOptions{AllowExternalSymlinks: opts.AllowExternalSymlinks}
	emptyOrMissing, existed, err := dirEmptyOrMissing(destDir)
	if err != nil {
		return IndexEntry{}, nil, nil, err
	}
	if !emptyOrMissing {
		entry, tree, skipped, err = FetchTreeByKey(ctx, openCAS, indexes, key, validate)
		if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		cas, err := openCAS(ctx, entry.RBEInstance)
		if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		mOpts := opts
		if mOpts.Download == nil {
			mOpts.Download = cas.DownloadFiles
		}
		if err := Materialize(ctx, destDir, tree, mOpts); err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		return entry, tree, skipped, nil
	}

	for _, idx := range indexes {
		e, err := idx.Lookup(ctx, key)
		if errors.Is(err, ErrNotPublished) {
			skipped = append(skipped, fmt.Errorf("%s: %w", idx, err))
			continue
		} else if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		cas, err := openCAS(ctx, e.RBEInstance)
		if err != nil {
			return IndexEntry{}, nil, skipped, err
		}
		blob, err := cas.ReadBlob(ctx, e.TreeDigest)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %w", idx, e, err))
			continue
		}
		tree, err := UnmarshalTree(blob, validate)
		if err != nil {
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %w", idx, e, err))
			continue
		}
		mOpts := opts
		if mOpts.Download == nil {
			mOpts.Download = cas.DownloadFiles
		}
		matCtx, cancelMat := context.WithCancel(ctx)
		var matErr error
		matDone := make(chan struct{})
		go func() {
			defer close(matDone)
			matErr = Materialize(matCtx, destDir, tree, mOpts)
		}()
		missing, missErr := cas.MissingBlobs(ctx, fileDigests(tree))
		if missErr != nil || len(missing) > 0 {
			cancelMat()
			<-matDone
			_ = cleanupDestDir(destDir, existed)
			if missErr != nil {
				return IndexEntry{}, nil, skipped, missErr
			}
			skipped = append(skipped, fmt.Errorf("%s: tree %s: %d blobs are no longer in CAS", idx, e, len(missing)))
			continue
		}
		<-matDone
		cancelMat()
		if matErr != nil {
			return IndexEntry{}, nil, skipped, matErr
		}
		return e, tree, skipped, nil
	}
	return IndexEntry{}, nil, skipped, fmt.Errorf("%w for key %q: %w", ErrNoUsableTree, key, errors.Join(skipped...))
}

func dirEmptyOrMissing(dir string) (emptyOrMissing, existed bool, err error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return true, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !fi.IsDir() {
		return false, true, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, true, err
	}
	return len(entries) == 0, true, nil
}

func cleanupDestDir(dir string, existed bool) error {
	if !existed {
		return os.RemoveAll(dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var firstErr error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// fileDigests returns the distinct file digests in t.
func fileDigests(t *Tree) []Digest {
	seen := map[Digest]bool{}
	var out []Digest
	var walk func(d Directory)
	walk = func(d Directory) {
		for _, f := range d.Files {
			if !seen[f.Digest] {
				seen[f.Digest] = true
				out = append(out, f.Digest)
			}
		}
		for _, sub := range d.Directories {
			walk(sub)
		}
	}
	walk(t.Root)
	return out
}
