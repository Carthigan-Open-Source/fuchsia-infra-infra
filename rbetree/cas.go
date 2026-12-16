// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	rbeclient "github.com/bazelbuild/remote-apis-sdks/go/pkg/client"
	rbedigest "github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	"github.com/bazelbuild/remote-apis-sdks/go/pkg/uploadinfo"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/auth/scopes"
)

// DefaultRBEService is the default RBE gRPC endpoint.
const DefaultRBEService = "remotebuildexecution.googleapis.com:443"

// EmptyDigest is the digest of a zero-byte blob.
var EmptyDigest = DigestBytes(nil)

// UploadEntry is a blob to upload to RBE CAS if missing, from Data or from the file at Path.
type UploadEntry struct {
	Digest Digest
	Data   []byte
	Path   string
}

// CASClient is the subset of the REAPI v2 ContentAddressableStorage that Push and
// FetchAndMaterialize use.
type CASClient interface {
	MissingBlobs(ctx context.Context, digests []Digest) ([]Digest, error)
	UploadIfMissing(ctx context.Context, entries []UploadEntry) (uploaded int, bytesMoved int64, err error)
	ReadBlob(ctx context.Context, d Digest) ([]byte, error)
	DownloadFiles(ctx context.Context, destDir string, files []DownloadFile) error
}

// CASClientOptions configures NewCASClient.
type CASClientOptions struct {
	InstanceName  string
	ServiceAddr   string       // defaults to DefaultRBEService
	Auth          auth.Options // LUCI auth defaults (optional)
	CredFile      string       // service account JSON key
	ActAsAccount  string       // service account to impersonate
	TLSCACertFile string       // PEM root certificates for TLS (optional)
	NoSecurity    bool         // plaintext and unauthenticated, for tests
}

// SDKCASClient implements CASClient with github.com/bazelbuild/remote-apis-sdks.
type SDKCASClient struct {
	client *rbeclient.Client
}

// NewCASClient connects to RBE CAS using LUCI authentication (a service-account
// key, LUCI_CONTEXT, GOOGLE_APPLICATION_CREDENTIALS, LUCI_AUTH_CREDENTIAL_HELPER,
// Application Default Credentials, or cached luci-auth login) and optional
// service-account impersonation. Blobs are compressed with zstd on ByteStream
// and, if the server advertises it, in batch RPCs.
func NewCASClient(ctx context.Context, opts CASClientOptions) (*SDKCASClient, error) {
	if opts.InstanceName == "" {
		return nil, fmt.Errorf("RBE instance name is required")
	}
	svc := cmp.Or(opts.ServiceAddr, DefaultRBEService)
	clientOpts := []rbeclient.Opt{
		rbeclient.CASConcurrency(max(64, runtime.NumCPU()*2)),
		rbeclient.CompressedBytestreamThreshold(0),
		rbeclient.RegularMode(0o644),
		rbeclient.ExecutableMode(0o755),
	}
	dial := rbeclient.DialParams{
		Service:       svc,
		NoSecurity:    opts.NoSecurity,
		TLSCACertFile: opts.TLSCACertFile,
	}
	if !opts.NoSecurity {
		creds, err := newAuthenticator(ctx, opts.Auth, opts.CredFile, opts.ActAsAccount).PerRPCCredentials()
		if err != nil {
			return nil, err
		}
		dial.UseExternalAuthToken = true
		dial.ExternalPerRPCCreds = &rbeclient.PerRPCCreds{Creds: creds}
	}
	cl, err := rbeclient.NewClient(ctx, opts.InstanceName, dial, clientOpts...)
	if err != nil {
		return nil, err
	}
	return &SDKCASClient{client: cl}, nil
}

// newAuthenticator returns a LUCI authenticator for Google Cloud APIs: authOpts
// with cloud scopes by default, an optional service-account key file and service
// account to impersonate, and Application Default Credentials allowed.
func newAuthenticator(ctx context.Context, authOpts auth.Options, credFile, actAsAccount string) *auth.Authenticator {
	if len(authOpts.Scopes) == 0 {
		authOpts.Scopes = scopes.CloudScopeSet()
	}
	if credFile != "" {
		authOpts.ServiceAccountJSONPath = credFile
	}
	if actAsAccount != "" {
		authOpts.ActAsServiceAccount = actAsAccount
	}
	if authOpts.GoogleADCPolicy == "" {
		if os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") != "" {
			authOpts.GoogleADCPolicy = auth.GoogleADCAlways
		} else {
			authOpts.GoogleADCPolicy = auth.GoogleADCAllow
		}
	}
	return auth.NewAuthenticator(ctx, auth.SilentLogin, authOpts)
}

// Close closes the underlying gRPC connections.
func (c *SDKCASClient) Close() error {
	return c.client.Close()
}

func sdkDigest(d Digest) rbedigest.Digest {
	return rbedigest.Digest{Hash: d.Hash, Size: d.SizeBytes}
}

// MissingBlobs returns the digests that RBE CAS does not have.
func (c *SDKCASClient) MissingBlobs(ctx context.Context, digests []Digest) ([]Digest, error) {
	var query []rbedigest.Digest
	for _, d := range digests {
		if err := d.Validate(); err != nil {
			return nil, err
		}
		if d != EmptyDigest {
			query = append(query, sdkDigest(d))
		}
	}
	if len(query) == 0 {
		return nil, nil
	}
	missing, err := c.client.MissingBlobs(ctx, query)
	if err != nil {
		return nil, err
	}
	out := make([]Digest, 0, len(missing))
	for _, m := range missing {
		out = append(out, Digest{Hash: m.Hash, SizeBytes: m.Size})
	}
	return out, nil
}

// UploadIfMissing uploads the entries that RBE CAS does not have.
func (c *SDKCASClient) UploadIfMissing(ctx context.Context, entries []UploadEntry) (int, int64, error) {
	var ue []*uploadinfo.Entry
	for _, e := range entries {
		if err := e.Digest.Validate(); err != nil {
			return 0, 0, err
		}
		switch {
		case e.Digest == EmptyDigest:
		case e.Path != "":
			ue = append(ue, uploadinfo.EntryFromFile(sdkDigest(e.Digest), e.Path))
		case DigestBytes(e.Data) != e.Digest:
			return 0, 0, fmt.Errorf("upload blob digest mismatch: declared %s, actual %s", e.Digest, DigestBytes(e.Data))
		default:
			ue = append(ue, uploadinfo.EntryFromBlob(e.Data))
		}
	}
	if len(ue) == 0 {
		return 0, 0, nil
	}
	uploaded, moved, err := c.client.UploadIfMissing(ctx, ue...)
	return len(uploaded), moved, err
}

// ReadBlob fetches a blob and verifies its digest.
func (c *SDKCASClient) ReadBlob(ctx context.Context, d Digest) ([]byte, error) {
	if err := d.Validate(); err != nil || d == EmptyDigest {
		return nil, err
	}
	data, _, err := c.client.ReadBlob(ctx, sdkDigest(d))
	if err != nil {
		return nil, err
	}
	if got := DigestBytes(data); got != d {
		return nil, fmt.Errorf("CAS ReadBlob digest mismatch for %s: got %s", d, got)
	}
	return data, nil
}

// DownloadFiles writes files under destDir, batching small blobs into BatchReadBlobs
// and streaming large ones over zstd ByteStream. Each distinct digest is fetched once.
// It has the signature of MaterializeOptions.Download.
func (c *SDKCASClient) DownloadFiles(ctx context.Context, destDir string, files []DownloadFile) error {
	destDir, err := filepath.Abs(destDir) // the SDK rejects outputs under a relative "."
	if err != nil {
		return err
	}
	outputs := map[rbedigest.Digest]*rbeclient.TreeOutput{}
	var copies [][2]DownloadFile // {source, copy} pairs with the same digest
	first := map[rbedigest.Digest]DownloadFile{}
	for _, f := range files {
		if err := f.Digest.Validate(); err != nil {
			return err
		}
		rel := filepath.Clean(filepath.FromSlash(f.RelPath))
		if rel == "." || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("invalid download path %q", f.RelPath)
		}
		f.RelPath = rel
		full := filepath.Join(destDir, rel)
		if err := os.RemoveAll(full); err != nil {
			return err
		}
		if f.Digest.SizeBytes == 0 {
			if err := writeRegular(full, nil, f.IsExecutable); err != nil {
				return err
			}
			continue
		}
		dg := sdkDigest(f.Digest)
		if src, ok := first[dg]; ok {
			copies = append(copies, [2]DownloadFile{src, f})
			continue
		}
		first[dg] = f
		outputs[dg] = &rbeclient.TreeOutput{Path: rel, Digest: dg, IsExecutable: f.IsExecutable}
	}
	if len(outputs) > 0 {
		if _, err := c.client.DownloadFiles(ctx, destDir, outputs); err != nil {
			return err
		}
		for _, out := range outputs {
			if out.IsExecutable {
				if err := os.Chmod(filepath.Join(destDir, out.Path), 0o755); err != nil {
					return err
				}
			}
		}
	}
	for _, cp := range copies {
		if err := copyFile(filepath.Join(destDir, cp[0].RelPath), filepath.Join(destDir, cp[1].RelPath), cp[1].IsExecutable); err != nil {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string, executable bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return writeMode(dst, executable)
}

func writeRegular(p string, data []byte, executable bool) error {
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return err
	}
	return writeMode(p, executable)
}

// writeMode sets p's mode to 0644 or 0755 regardless of the umask.
func writeMode(p string, executable bool) error {
	if executable {
		return os.Chmod(p, 0o755)
	}
	return os.Chmod(p, 0o644)
}

// PushOptions configures Push.
type PushOptions struct {
	BuildOptions

	// RBEInstance is the REAPI v2 instance of cas, which the manifest records.
	RBEInstance string

	// Metadata is optional producer-defined JSON metadata to embed in the
	// manifest. Must be representable as a google.protobuf.Struct and at most
	// MaxMetadataBytes when encoded.
	Metadata map[string]any
}

// PushResult summarizes a Push.
type PushResult struct {
	Tree *Tree `json:"-"`
	// Manifest is the encoded manifest (see MarshalManifest) to store at URLs.
	Manifest []byte `json:"-"`
	// TreeDigest is the REAPI digest of the tree's root Directory.
	TreeDigest Digest `json:"tree_digest"`
	// ManifestSHA256 and ManifestBytes describe Manifest, so that whoever
	// promotes a staged manifest can check it is the one the producer wrote.
	ManifestSHA256   string `json:"manifest_sha256"`
	ManifestBytes    int64  `json:"manifest_bytes"`
	RBEInstance      string `json:"rbe_instance"`
	Directories      int    `json:"directories"`
	Files            int    `json:"files"`
	Symlinks         int    `json:"symlinks"`
	VirtualStubCount int    `json:"virtual_stub_digests"`
	LocalFileCount   int    `json:"local_file_digests"`
	UploadedBlobs    int    `json:"uploaded_blobs"`
	BytesMoved       int64  `json:"bytes_moved"`
	// RelocationVars and RelocationFiles are the tree's Relocation variables and
	// the number of files it lists.
	RelocationVars  map[string]string `json:"relocation_vars,omitempty"`
	RelocationFiles int               `json:"relocation_files,omitempty"`
	// RelocationSkipped lists the files that contain a relocation path but won't be
	// relocated (see BuildResult.RelocationSkipped).
	RelocationSkipped      []RelocationSkip `json:"relocation_skipped,omitempty"`
	RelocationSkippedCount int              `json:"relocation_skipped_count,omitempty"`
	// Metadata is the producer-defined JSON metadata embedded in the manifest, if any.
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Push snapshots rootDir with BuildTree, uploads the missing file contents to RBE
// CAS, and returns the encoded manifest of the tree, for the caller to store.
func Push(ctx context.Context, cas CASClient, rootDir string, opts PushOptions) (*PushResult, error) {
	built, err := BuildTree(rootDir, opts.BuildOptions)
	if err != nil {
		return nil, err
	}
	manifest, err := MarshalManifest(Manifest{RBEInstance: opts.RBEInstance, Tree: built.Tree, Metadata: opts.Metadata})
	if err != nil {
		return nil, err
	}
	treeDigest, err := RootDigest(built.Tree)
	if err != nil {
		return nil, err
	}

	sorted := func(m map[Digest]string) []Digest {
		ds := make([]Digest, 0, len(m))
		for d := range m {
			ds = append(ds, d)
		}
		slices.SortFunc(ds, func(a, b Digest) int {
			return cmp.Or(cmp.Compare(a.Hash, b.Hash), cmp.Compare(a.SizeBytes, b.SizeBytes))
		})
		return ds
	}
	var entries []UploadEntry
	for _, d := range sorted(built.LocalFiles) {
		entries = append(entries, UploadEntry{Digest: d, Path: built.LocalFiles[d]})
	}
	// casfs stubs normally refer to blobs already in CAS. Only read the ones CAS has
	// dropped.
	missing, err := cas.MissingBlobs(ctx, sorted(built.VirtualStubs))
	if err != nil {
		return nil, err
	}
	for _, d := range missing {
		entries = append(entries, UploadEntry{Digest: d, Path: built.VirtualStubs[d]})
	}
	uploaded, moved, err := cas.UploadIfMissing(ctx, entries)
	if err != nil {
		return nil, err
	}

	dirs, files, syms := built.Tree.Counts()
	res := &PushResult{
		Tree:             built.Tree,
		Manifest:         manifest,
		TreeDigest:       treeDigest,
		ManifestSHA256:   SHA256Hex(manifest),
		ManifestBytes:    int64(len(manifest)),
		RBEInstance:      opts.RBEInstance,
		Directories:      dirs,
		Files:            files,
		Symlinks:         syms,
		VirtualStubCount: len(built.VirtualStubs),
		LocalFileCount:   len(built.LocalFiles),
		UploadedBlobs:    uploaded,
		BytesMoved:       moved,
	}
	if r := built.Tree.Relocation; r != nil {
		res.RelocationVars, res.RelocationFiles = r.Vars, len(r.Files)
		res.RelocationSkipped, res.RelocationSkippedCount = built.RelocationSkipped, len(built.RelocationSkipped)
	}
	if len(opts.Metadata) > 0 {
		res.Metadata = opts.Metadata
	}
	return res, nil
}
