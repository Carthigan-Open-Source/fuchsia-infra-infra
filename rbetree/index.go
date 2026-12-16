// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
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
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// ErrNotPublished is returned by Index.Read when no manifest is stored at the URL.
var ErrNotPublished = errors.New("no manifest is published at the URL")

// ErrNoUsableTree is returned by FetchManifest when no URL has a usable tree.
var ErrNoUsableTree = errors.New("no usable tree")

// ErrExists is returned by Index.Create when the URL already holds different bytes.
var ErrExists = errors.New("a different manifest already exists at the URL")

// ErrTooLarge is returned by Index.ReadLimit when the object exceeds the byte limit.
var ErrTooLarge = errors.New("object exceeds size limit")

// ErrManifestSHA256Mismatch is recorded in skipped URLs when the manifest bytes
// read from a URL do not match the expected SHA-256 digest.
var ErrManifestSHA256Mismatch = errors.New("manifest SHA-256 mismatch")

// maxObjectNameBytes keeps object names under the 1024-byte GCS limit.
const maxObjectNameBytes = 1024

// IndexOptions configures OpenIndex.
type IndexOptions struct {
	Auth         auth.Options // LUCI auth defaults (optional)
	CredFile     string       // service account JSON key
	ActAsAccount string       // service account to impersonate
	GCSEndpoint  string       // GCS JSON API endpoint, for tests
	NoAuth       bool         // unauthenticated, for tests
}

// Index reads, writes and lists manifests by URL:
//
//   - gs://<bucket>/<object>: a GCS object. Write access is per producer through
//     IAM on the bucket or on a managed folder. GCS requests use the same LUCI
//     credentials as RBE CAS.
//   - file:///<path>: a local file, for tests and local use.
//
// Prefixes for List are URLs of the same form, matched as string prefixes of
// object names (or of paths, for file:// URLs).
type Index struct {
	opts   IndexOptions
	client *storage.Client // created on first gs:// use
}

// OpenIndex returns an Index. It connects to GCS on first use of a gs:// URL.
func OpenIndex(opts IndexOptions) *Index { return &Index{opts: opts} }

// Close releases the Index's GCS client, if any.
func (x *Index) Close() error {
	if x.client == nil {
		return nil
	}
	return x.client.Close()
}

func (x *Index) gcs(ctx context.Context) (*storage.Client, error) {
	if x.client != nil {
		return x.client, nil
	}
	var clientOpts []option.ClientOption
	if x.opts.NoAuth {
		clientOpts = append(clientOpts, option.WithoutAuthentication())
	} else {
		ts, err := newAuthenticator(ctx, x.opts.Auth, x.opts.CredFile, x.opts.ActAsAccount).TokenSource()
		if err != nil {
			return nil, err
		}
		clientOpts = append(clientOpts, option.WithTokenSource(ts))
	}
	if x.opts.GCSEndpoint != "" {
		clientOpts = append(clientOpts, option.WithEndpoint(x.opts.GCSEndpoint), storage.WithJSONReads())
	}
	client, err := storage.NewClient(ctx, clientOpts...)
	if err != nil {
		return nil, err
	}
	x.client = client
	return client, nil
}

// location is a parsed manifest URL or URL prefix.
type location struct {
	bucket string // gs:// only
	name   string // GCS object name, or absolute local path for file://
}

func (l location) String() string {
	if l.bucket != "" {
		return "gs://" + l.bucket + "/" + l.name
	}
	return "file://" + l.name
}

// parseURL parses a gs://<bucket>/<object> or file:///<absolute path> URL. For a
// prefix, the object name or path may end with "/" (or, for gs://, be empty).
func parseURL(raw string, prefix bool) (location, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return location{}, fmt.Errorf("invalid URL %q: %w", raw, err)
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return location{}, fmt.Errorf("invalid URL %q: unexpected query, fragment or user", raw)
	}
	switch u.Scheme {
	case "gs":
		name := strings.TrimPrefix(u.Path, "/")
		if u.Host == "" {
			return location{}, fmt.Errorf("invalid URL %q: no bucket", raw)
		}
		if err := validateName(name, prefix); err != nil {
			return location{}, fmt.Errorf("invalid URL %q: %w", raw, err)
		}
		return location{bucket: u.Host, name: name}, nil
	case "file":
		if u.Host != "" || !path.IsAbs(u.Path) {
			return location{}, fmt.Errorf("invalid URL %q: want file:///<absolute path>", raw)
		}
		if err := validateName(strings.TrimPrefix(u.Path, "/"), prefix); err != nil {
			return location{}, fmt.Errorf("invalid URL %q: %w", raw, err)
		}
		return location{name: u.Path}, nil
	default:
		return location{}, fmt.Errorf("invalid URL %q: want gs://<bucket>/<object> or file:///<path>", raw)
	}
}

// validateName checks an object name or relative path: UTF-8 of at most 1024 bytes,
// without control characters or backslashes, made of '/'-separated segments that are
// neither empty, ".", nor "..". A prefix may be empty or end with "/".
func validateName(name string, prefix bool) error {
	if prefix {
		if name == "" {
			return nil
		}
		name = strings.TrimSuffix(name, "/")
	}
	switch {
	case name == "":
		return errors.New("empty object name")
	case len(name) > maxObjectNameBytes:
		return fmt.Errorf("object name is %d bytes, more than %d", len(name), maxObjectNameBytes)
	case !utf8.ValidString(name):
		return errors.New("object name is not valid UTF-8")
	case strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '\\' }):
		return errors.New("object name contains a control character or backslash")
	}
	for seg := range strings.SplitSeq(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("object name has an empty, \".\" or \"..\" segment")
		}
	}
	return nil
}

// ValidateURL checks that raw is a manifest URL that Index accepts.
func ValidateURL(raw string) error {
	_, err := parseURL(raw, false)
	return err
}

// ValidatePrefixURL checks that raw is a URL prefix that Index.List accepts.
func ValidatePrefixURL(raw string) error {
	_, err := parseURL(raw, true)
	return err
}

// Read returns the manifest bytes stored at rawURL, or ErrNotPublished.
func (x *Index) Read(ctx context.Context, rawURL string) ([]byte, error) {
	loc, err := parseURL(rawURL, false)
	if err != nil {
		return nil, err
	}
	if loc.bucket == "" {
		raw, err := os.ReadFile(loc.name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotPublished
		}
		return raw, err
	}
	client, err := x.gcs(ctx)
	if err != nil {
		return nil, err
	}
	r, err := client.Bucket(loc.bucket).Object(loc.name).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil, ErrNotPublished
	} else if err != nil {
		return nil, fmt.Errorf("reading %s: %w", loc, err)
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", loc, err)
	}
	return raw, nil
}

// ReadLimit returns the exact bytes stored at rawURL if the object is at most
// maxBytes long, ErrNotPublished if no object exists there, or ErrTooLarge if
// the object exceeds maxBytes.
func (x *Index) ReadLimit(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, fmt.Errorf("invalid maxBytes %d: must be >= 0", maxBytes)
	}
	loc, err := parseURL(rawURL, false)
	if err != nil {
		return nil, err
	}
	limit := maxBytes + 1
	if maxBytes == math.MaxInt64 {
		limit = math.MaxInt64
	}
	if loc.bucket == "" {
		f, err := os.Open(loc.name)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotPublished
		}
		if err != nil {
			return nil, err
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, limit))
		if err != nil {
			return nil, err
		}
		if int64(len(raw)) > maxBytes {
			return nil, fmt.Errorf("%s: %w (%d bytes)", loc, ErrTooLarge, maxBytes)
		}
		return raw, nil
	}
	client, err := x.gcs(ctx)
	if err != nil {
		return nil, err
	}
	r, err := client.Bucket(loc.bucket).Object(loc.name).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil, ErrNotPublished
	} else if err != nil {
		return nil, fmt.Errorf("reading %s: %w", loc, err)
	}
	defer r.Close()
	if r.Attrs.Size > maxBytes {
		return nil, fmt.Errorf("%s: %w (%d > %d bytes)", loc, ErrTooLarge, r.Attrs.Size, maxBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", loc, err)
	}
	if int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%s: %w (%d bytes)", loc, ErrTooLarge, maxBytes)
	}
	return raw, nil
}

// Write stores raw at rawURL, unless rawURL already holds exactly raw. It reports
// whether it replaced different contents. Whether an existing object may be
// replaced is up to the store's access control (create-only prefixes reject it).
func (x *Index) Write(ctx context.Context, rawURL string, raw []byte) (replaced bool, err error) {
	loc, err := parseURL(rawURL, false)
	if err != nil {
		return false, err
	}
	old, err := x.Read(ctx, rawURL)
	if err == nil && bytes.Equal(old, raw) {
		return false, nil
	} else if err != nil && !errors.Is(err, ErrNotPublished) {
		return false, err
	}
	replaced = err == nil
	if loc.bucket == "" {
		return replaced, writeFileAtomic(loc.name, raw)
	}
	client, err := x.gcs(ctx)
	if err != nil {
		return false, err
	}
	w := client.Bucket(loc.bucket).Object(loc.name).NewWriter(ctx)
	w.ChunkSize = 0 // one request
	w.ContentType = "application/octet-stream"
	if _, err := w.Write(raw); err != nil {
		w.Close()
		return false, fmt.Errorf("writing %s: %w", loc, err)
	}
	if err := w.Close(); err != nil {
		return false, fmt.Errorf("writing %s: %w", loc, err)
	}
	return replaced, nil
}

// Create stores raw at rawURL only if nothing is stored there yet: for gs://, with
// an ifGenerationMatch=0 precondition, so it also works with create-only
// (objectCreator) access. If rawURL already holds exactly raw, Create writes
// nothing and reports created=false, so a retry is a no-op; if it holds anything
// else, Create returns ErrExists.
func (x *Index) Create(ctx context.Context, rawURL string, raw []byte) (created bool, err error) {
	loc, err := parseURL(rawURL, false)
	if err != nil {
		return false, err
	}
	if loc.bucket == "" {
		err = createFile(loc.name, raw)
	} else {
		err = x.createObject(ctx, loc, raw)
	}
	if !errors.Is(err, fs.ErrExist) {
		return err == nil, err
	}
	old, err := x.Read(ctx, rawURL)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(old, raw) {
		return false, fmt.Errorf("%s: %w", loc, ErrExists)
	}
	return false, nil
}

// createObject uploads raw if the object doesn't exist, or returns fs.ErrExist.
func (x *Index) createObject(ctx context.Context, loc location, raw []byte) error {
	client, err := x.gcs(ctx)
	if err != nil {
		return err
	}
	w := client.Bucket(loc.bucket).Object(loc.name).If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	w.ChunkSize = 0 // one request
	w.ContentType = "application/octet-stream"
	if _, err := w.Write(raw); err != nil {
		w.Close()
		return fmt.Errorf("writing %s: %w", loc, err)
	}
	err = w.Close()
	var gerr *googleapi.Error
	if errors.As(err, &gerr) && gerr.Code == 412 { // precondition failed: the object exists
		return fs.ErrExist
	} else if err != nil {
		return fmt.Errorf("writing %s: %w", loc, err)
	}
	return nil
}

// createFile writes raw to p if p doesn't exist, or returns fs.ErrExist. The
// final link is atomic, so concurrent creators can't both succeed.
func createFile(p string, raw []byte) error {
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
	if err := os.Link(tmp.Name(), p); errors.Is(err, fs.ErrExist) {
		return fs.ErrExist
	} else if err != nil {
		return err
	}
	return nil
}

func writeFileAtomic(p string, raw []byte) error {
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
}

// List returns the URLs of the manifests whose URLs start with prefixURL, in
// lexical order.
func (x *Index) List(ctx context.Context, prefixURL string) ([]string, error) {
	loc, err := parseURL(prefixURL, true)
	if err != nil {
		return nil, err
	}
	if loc.bucket == "" {
		return listFiles(loc.name)
	}
	client, err := x.gcs(ctx)
	if err != nil {
		return nil, err
	}
	q := &storage.Query{Prefix: loc.name}
	if err := q.SetAttrSelection([]string{"Name"}); err != nil {
		return nil, err
	}
	var urls []string
	for it := client.Bucket(loc.bucket).Objects(ctx, q); ; {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return urls, nil
		} else if err != nil {
			return nil, fmt.Errorf("listing %s: %w", loc, err)
		}
		urls = append(urls, location{bucket: loc.bucket, name: attrs.Name}.String())
	}
}

// listFiles lists the regular files whose paths start with prefix, skipping
// Write's temporary files.
func listFiles(prefix string) ([]string, error) {
	// Walk the deepest directory that contains every match.
	root := prefix
	if !strings.HasSuffix(root, "/") {
		root = path.Dir(root)
	}
	var urls []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		p = filepath.ToSlash(p)
		if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".tmp-") && strings.HasPrefix(p, prefix) {
			urls = append(urls, location{name: p}.String())
		}
		return nil
	})
	slices.Sort(urls)
	return urls, err
}

// CASOpener returns a CAS client for an RBE instance. FetchManifest may call it
// several times with the same instance, so it should reuse clients.
type CASOpener func(ctx context.Context, instance string) (CASClient, error)

// readAndVerifyManifest reads rawURL once, optionally verifies its SHA-256
// against expectedSHA256 before parsing, and unmarshals it with validate.
// Skip-worthy failures (not published, SHA-256 mismatch, invalid manifest) are
// returned in skipErr; fatal errors (invalid URL, permission denied, I/O error)
// are returned in err.
func readAndVerifyManifest(ctx context.Context, index *Index, rawURL, expectedSHA256 string, validate ValidateOptions) (m Manifest, skipErr, err error) {
	raw, err := index.Read(ctx, rawURL)
	if errors.Is(err, ErrNotPublished) {
		return Manifest{}, fmt.Errorf("%s: %w", rawURL, err), nil
	} else if err != nil {
		return Manifest{}, nil, err
	}
	if expectedSHA256 != "" {
		if got := SHA256Hex(raw); got != expectedSHA256 {
			return Manifest{}, fmt.Errorf("%s: %w: got %s, want %s", rawURL, ErrManifestSHA256Mismatch, got, expectedSHA256), nil
		}
	}
	m, err = UnmarshalManifest(raw, validate)
	if err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", rawURL, err), nil
	}
	return m, nil, nil
}

// FetchManifest reads the manifest at each URL in order and returns the first one
// whose tree is valid under opts and whose file blobs are all in the CAS of its
// RBE instance. skipped explains each URL it passed over: no manifest there, an
// invalid manifest, or blobs that CAS has evicted. Errors reading a URL or opening
// a CAS client (for example, permission denied) are returned rather than skipped.
func FetchManifest(ctx context.Context, openCAS CASOpener, index *Index, urls []string, opts ValidateOptions) (usedURL string, m Manifest, skipped []error, err error) {
	return fetchManifest(ctx, openCAS, index, urls, opts, "")
}

func fetchManifest(ctx context.Context, openCAS CASOpener, index *Index, urls []string, opts ValidateOptions, expectedSHA256 string) (usedURL string, m Manifest, skipped []error, err error) {
	for _, u := range urls {
		m, skipErr, err := readAndVerifyManifest(ctx, index, u, expectedSHA256, opts)
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		if skipErr != nil {
			skipped = append(skipped, skipErr)
			continue
		}
		cas, err := openCAS(ctx, m.RBEInstance)
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		missing, err := cas.MissingBlobs(ctx, fileDigests(m.Tree))
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		if len(missing) > 0 {
			skipped = append(skipped, fmt.Errorf("%s: %d blobs are no longer in CAS of %s", u, len(missing), m.RBEInstance))
			continue
		}
		return u, m, skipped, nil
	}
	return "", Manifest{}, skipped, fmt.Errorf("%w: %w", ErrNoUsableTree, errors.Join(skipped...))
}

// FetchAndMaterializeManifest reads the manifest at each URL in order and
// materializes the first valid tree whose file blobs are all in CAS into
// destDir. When destDir is absent or empty, the CAS blob-presence check
// overlaps with Materialize; if any blob is missing, Materialize is canceled
// and destDir is restored to its original absent or empty state before trying
// the next URL. When destDir already has entries, blob presence is verified
// before writing anything.
func FetchAndMaterializeManifest(ctx context.Context, openCAS CASOpener, index *Index, urls []string, destDir string, opts MaterializeOptions) (usedURL string, m Manifest, skipped []error, err error) {
	if opts.ManifestSHA256 != "" {
		if err := ValidateSHA256Hex(opts.ManifestSHA256); err != nil {
			return "", Manifest{}, nil, err
		}
	}
	validate := ValidateOptions{AllowExternalSymlinks: opts.AllowExternalSymlinks}
	emptyOrMissing, existed, err := dirEmptyOrMissing(destDir)
	if err != nil {
		return "", Manifest{}, nil, err
	}
	if !emptyOrMissing {
		usedURL, m, skipped, err = fetchManifest(ctx, openCAS, index, urls, validate, opts.ManifestSHA256)
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		cas, err := openCAS(ctx, m.RBEInstance)
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		mOpts := opts
		if mOpts.Download == nil {
			mOpts.Download = cas.DownloadFiles
		}
		if err := Materialize(ctx, destDir, m.Tree, mOpts); err != nil {
			return "", Manifest{}, skipped, err
		}
		return usedURL, m, skipped, nil
	}

	for _, u := range urls {
		m, skipErr, err := readAndVerifyManifest(ctx, index, u, opts.ManifestSHA256, validate)
		if err != nil {
			return "", Manifest{}, skipped, err
		}
		if skipErr != nil {
			skipped = append(skipped, skipErr)
			continue
		}
		cas, err := openCAS(ctx, m.RBEInstance)
		if err != nil {
			return "", Manifest{}, skipped, err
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
			matErr = Materialize(matCtx, destDir, m.Tree, mOpts)
		}()
		missing, missErr := cas.MissingBlobs(ctx, fileDigests(m.Tree))
		if missErr != nil || len(missing) > 0 {
			cancelMat()
			<-matDone
			_ = cleanupDestDir(destDir, existed)
			if missErr != nil {
				return "", Manifest{}, skipped, missErr
			}
			skipped = append(skipped, fmt.Errorf("%s: %d blobs are no longer in CAS of %s", u, len(missing), m.RBEInstance))
			continue
		}
		<-matDone
		cancelMat()
		if matErr != nil {
			return "", Manifest{}, skipped, matErr
		}
		return u, m, skipped, nil
	}
	return "", Manifest{}, skipped, fmt.Errorf("%w: %w", ErrNoUsableTree, errors.Join(skipped...))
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
