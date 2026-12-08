// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package rbetree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.chromium.org/luci/auth"
	"go.chromium.org/luci/lucictx"

	"go.fuchsia.dev/infra/rbetree/rbetreetest"
)

func newTestClient(t *testing.T, cas *rbetreetest.CAS) *SDKCASClient {
	t.Helper()
	c, err := NewCASClient(context.Background(), CASClientOptions{InstanceName: "projects/p/instances/i", ServiceAddr: cas.Addr, NoSecurity: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestPushAndMaterialize(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	cas := rbetreetest.NewCAS(t, false)
	client := newTestClient(t, cas)
	ctx := context.Background()

	src := t.TempDir()
	large := bytes.Repeat([]byte("ninja-deps-record-"), 250000) // > rbetreetest.MaxBatchBytes
	shared := []byte("build shared: phony\n")
	contents := map[string][]byte{
		"build.ninja": []byte("subninja tc_a/shared.ninja\n"), "tc_a/shared.ninja": shared, "tc_b/shared.ninja": shared,
		"empty.ninja": nil, ".ninja_deps": large, "dup/.ninja_deps": large, "obj/foo.o": []byte("elf"),
	}
	for rel, data := range contents {
		writeFile(t, src, rel, data, 0o644)
	}
	writeFile(t, src, "exec.ninja", []byte("#!/bin/sh\n"), 0o755)
	contents["exec.ninja"] = []byte("#!/bin/sh\n")
	// casfs stubs: one whose blob CAS has (must not be opened) and one CAS has dropped.
	kept, dropped := []byte("rbe-output-kept"), []byte("rbe-output-dropped")
	cas.Put(kept)
	keptPath := writeFile(t, src, "obj/kept.o", kept, 0o000)
	droppedPath := writeFile(t, src, "obj/dropped.o", dropped, 0o644)
	xattrs := map[string]Digest{keptPath: DigestBytes(kept), droppedPath: DigestBytes(dropped)}
	getXattr := func(p, attr string) ([]byte, error) {
		if d, ok := xattrs[p]; ok && attr == CasfsRBEARIHashXattr {
			return []byte(d.Hash), nil
		}
		return nil, syscall.ENODATA
	}

	pushed, err := Push(ctx, client, src, PushOptions{BuildOptions: BuildOptions{GetXattr: getXattr}, RBEInstance: "projects/p/instances/i"})
	if err != nil {
		t.Fatal(err)
	}
	// build.ninja, shared.ninja, large, foo.o, exec.ninja and dropped.o. The manifest
	// is not uploaded to CAS.
	if pushed.UploadedBlobs != 6 || pushed.VirtualStubCount != 2 || !cas.Has(DigestBytes(dropped).String()) {
		t.Fatalf("Push = %+v, want 6 uploads including obj/dropped.o", pushed)
	}
	if pushed.ManifestSHA256 != SHA256Hex(pushed.Manifest) || pushed.ManifestBytes != int64(len(pushed.Manifest)) || pushed.RBEInstance != "projects/p/instances/i" {
		t.Fatalf("Push = %+v, want the manifest's SHA-256, size and RBE instance", pushed)
	}
	if rootDigest, err := RootDigest(pushed.Tree); err != nil || pushed.TreeDigest != rootDigest {
		t.Fatalf("TreeDigest = %v, want root directory digest %v (%v)", pushed.TreeDigest, rootDigest, err)
	}
	m, err := UnmarshalManifest(pushed.Manifest, ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(pushed.Tree, m.Tree); diff != "" || m.RBEInstance != "projects/p/instances/i" {
		t.Fatalf("manifest %q, tree diff (-want +got):\n%s", m.RBEInstance, diff)
	}

	reads, streams := cas.BatchReads.Load(), cas.StreamReads.Load()
	dest := t.TempDir()
	setXattr, gotARI := recordXattrs(dest)
	clampTime := time.Date(2026, 11, 16, 8, 30, 0, 123456789, time.UTC)
	err = Materialize(ctx, dest, m.Tree, MaterializeOptions{
		Workers:    8,
		ClampMtime: &clampTime,
		SetXattr:   setXattr,
		DirectDownload: func(rel string, _ FileNode) bool {
			return strings.HasSuffix(rel, ".ninja") || strings.HasSuffix(rel, ".ninja_deps")
		},
		Download: client.DownloadFiles,
	})
	if err != nil {
		t.Fatal(err)
	}
	// One batch for the small build-graph files; one stream for one copy of large.
	if got, want := [2]int32{cas.BatchReads.Load() - reads, cas.StreamReads.Load() - streams}, [2]int32{1, 1}; got != want {
		t.Fatalf("(BatchReadBlobs, ByteStream.Read) = %v, want %v", got, want)
	}
	stubs := slices.Sorted(maps.Keys(gotARI))
	if want := []string{"obj/dropped.o", "obj/foo.o", "obj/kept.o"}; !slices.Equal(stubs, want) {
		t.Fatalf("stubs = %v, want %v", stubs, want)
	}
	for rel, want := range contents {
		if strings.HasPrefix(rel, "obj/") {
			continue
		}
		p := filepath.Join(dest, rel)
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %d bytes, %v; want %d bytes", rel, len(got), err, len(want))
		}
		fi, _ := os.Stat(p)
		wantPerm := os.FileMode(0o644)
		if rel == "exec.ninja" {
			wantPerm = 0o755
		}
		if fi.Mode().Perm() != wantPerm || fi.ModTime().UnixNano() != clampTime.UnixNano() {
			t.Fatalf("%s: perm %v mtime %v, want %v %v", rel, fi.Mode().Perm(), fi.ModTime(), wantPerm, clampTime)
		}
	}
	for _, bad := range []string{"", ".", "../escape", "/abs"} {
		if err := client.DownloadFiles(ctx, dest, []DownloadFile{{RelPath: bad, Digest: EmptyDigest}}); err == nil {
			t.Errorf("DownloadFiles(%q) succeeded, want error", bad)
		}
	}
}

func TestNewCASClientHonorsBatchUpdateCapabilities(t *testing.T) {
	t.Parallel()
	for _, zstdBatch := range []bool{false, true} {
		cas := rbetreetest.NewCAS(t, zstdBatch)
		src := t.TempDir()
		writeFile(t, src, "a.ninja", []byte("rule a\n"), 0o644)
		writeFile(t, src, "b.ninja", []byte("rule b\n"), 0o644)
		writeFile(t, src, ".ninja_deps", bytes.Repeat([]byte("bytestream-"), 500000), 0o644)
		res, err := Push(context.Background(), newTestClient(t, cas), src, PushOptions{RBEInstance: "projects/p/instances/i"})
		if err != nil {
			t.Fatal(err)
		}
		if res.UploadedBlobs != 3 || cas.BatchUpdates.Load() == 0 || cas.StreamWritesZstd.Load() != 1 {
			t.Fatalf("zstdBatch=%v: uploaded %d, %d batch updates, %d zstd stream writes; want 3, >0, 1",
				zstdBatch, res.UploadedBlobs, cas.BatchUpdates.Load(), cas.StreamWritesZstd.Load())
		}
		if got := cas.BatchUpdatesZstd.Load() > 0; got != zstdBatch {
			t.Fatalf("zstdBatch=%v: zstd used in BatchUpdateBlobs = %v", zstdBatch, got)
		}
	}
}

func TestNewCASClientCredentialHelperAndFailFast(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell helper script")
	}
	cas, caPath := rbetreetest.NewTLSCAS(t, "helper-token-abc")
	binDir := t.TempDir()
	sentinel := filepath.Join(t.TempDir(), "gcloud-ran")
	gcloudShim := filepath.Join(binDir, "gcloud")
	if err := os.WriteFile(gcloudShim, fmt.Appendf(nil, "#!/bin/sh\necho ran > %q\nexit 1\n", sentinel), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	// lucictx reads LUCI_CONTEXT once at process start, so setting the env var
	// here is too late. On LUCI builders it carries a local_auth section, which
	// luci/auth prefers over the credential helper; clear it in the context.
	ctx := lucictx.SetLocalAuth(context.Background(), nil)
	t.Setenv("GCE_METADATA_HOST", "127.0.0.1:1")
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	// 1. Without credentials, NewCASClient fails immediately without invoking gcloud.
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "")
	_, err := NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   cas.Addr,
		TLSCACertFile: caPath,
		Auth: auth.Options{
			ClientID:          "test-id",
			ClientSecret:      "test-secret",
			LoginSessionsHost: "login.example.com",
			SecretsDir:        t.TempDir(),
		},
	})
	if !errors.Is(err, auth.ErrLoginRequired) {
		t.Fatalf("unauthenticated NewCASClient err = %v, want %v", err, auth.ErrLoginRequired)
	}
	if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
		t.Fatalf("gcloud fallback was invoked unexpectedly")
	}

	// 2. A failing LUCI_AUTH_CREDENTIAL_HELPER fails immediately without invoking gcloud.
	badHelper := filepath.Join(binDir, "bad-helper")
	if err := os.WriteFile(badHelper, []byte("#!/bin/sh\necho 'helper boom' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", badHelper)
	if _, err := NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   cas.Addr,
		TLSCACertFile: caPath,
	}); err == nil {
		t.Fatalf("expected error from failing credential helper")
	}
	if _, statErr := os.Stat(sentinel); !os.IsNotExist(statErr) {
		t.Fatalf("gcloud fallback was invoked after helper failure")
	}

	// 3. A valid LUCI_AUTH_CREDENTIAL_HELPER authenticates RPCs over TLS.
	goodHelper := filepath.Join(binDir, "good-helper")
	exp := time.Now().UTC().Add(30 * time.Minute).Format(time.UnixDate)
	script := fmt.Sprintf("#!/bin/sh\ncase \"$*\" in\n  *https://www.googleapis.com/auth/cloud-platform*) ;;\n  *) echo \"missing cloud-platform scope: $*\" >&2; exit 3 ;;\nesac\nprintf '{\"token\":\"helper-token-abc\",\"expiry\":%q}\\n'\n", exp)
	if err := os.WriteFile(goodHelper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", goodHelper)

	cl, err := NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   cas.Addr,
		TLSCACertFile: caPath,
		Auth:          auth.Options{SecretsDir: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("NewCASClient with credential helper: %v", err)
	}
	defer cl.Close()

	want := []byte("authenticated-cas-blob")
	d := DigestBytes(want)
	if _, _, err := cl.UploadIfMissing(ctx, []UploadEntry{{Digest: d, Data: want}}); err != nil {
		t.Fatalf("UploadIfMissing: %v", err)
	}
	got, err := cl.ReadBlob(ctx, d)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadBlob = %q, %v; want %q", got, err, want)
	}
}

func TestNewCASClientADCAutoDetectsGCEMetadata(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell helper script")
	}
	metaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") != "Google" {
			http.Error(w, "missing Metadata-Flavor", http.StatusForbidden)
			return
		}
		w.Header().Set("Metadata-Flavor", "Google")
		switch r.URL.Path {
		case "/computeMetadata/v1/instance/service-accounts/default/token":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"gce-token-xyz","expires_in":3600,"token_type":"Bearer"}`)
		case "/computeMetadata/v1/project/project-id":
			fmt.Fprint(w, "test-project")
		default:
			http.NotFound(w, r)
		}
	}))
	defer metaSrv.Close()

	cas, caPath := rbetreetest.NewTLSCAS(t, "gce-token-xyz")
	ctx := lucictx.SetLocalAuth(context.Background(), nil)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "")
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(metaSrv.URL, "http://"))

	// 1. With no CredFile, LUCI_CONTEXT, or credential helper, default auth
	// options (GoogleADCPolicy == "") fall back to ADC / GCE metadata.
	cl, err := NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   cas.Addr,
		TLSCACertFile: caPath,
		Auth:          auth.Options{SecretsDir: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("NewCASClient with GCE metadata ADC: %v", err)
	}
	defer cl.Close()

	want := []byte("gce-authenticated-blob")
	d := DigestBytes(want)
	if _, _, err := cl.UploadIfMissing(ctx, []UploadEntry{{Digest: d, Data: want}}); err != nil {
		t.Fatalf("UploadIfMissing: %v", err)
	}
	got, err := cl.ReadBlob(ctx, d)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadBlob = %q, %v; want %q", got, err, want)
	}

	// 2. A configured credential helper still takes precedence over GCE metadata
	// ADC (so developer Cloudtops authenticate as the user, not the VM SA).
	helperCAS, helperCA := rbetreetest.NewTLSCAS(t, "helper-wins-token")
	helper := filepath.Join(t.TempDir(), "cred-helper")
	exp := time.Now().UTC().Add(30 * time.Minute).Format(time.UnixDate)
	if err := os.WriteFile(helper, fmt.Appendf(nil, "#!/bin/sh\nprintf '{\"token\":\"helper-wins-token\",\"expiry\":%q}\\n'\n", exp), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", helper)
	hcl, err := NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   helperCAS.Addr,
		TLSCACertFile: helperCA,
		Auth:          auth.Options{SecretsDir: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("NewCASClient with credential helper + GCE metadata: %v", err)
	}
	defer hcl.Close()
	if _, _, err := hcl.UploadIfMissing(ctx, []UploadEntry{{Digest: d, Data: want}}); err != nil {
		t.Fatalf("UploadIfMissing via credential helper: %v", err)
	}

	// 3. Explicit GoogleADCNever is respected and does not use GCE metadata.
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "")
	_, err = NewCASClient(ctx, CASClientOptions{
		InstanceName:  "projects/p/instances/i",
		ServiceAddr:   cas.Addr,
		TLSCACertFile: caPath,
		Auth: auth.Options{
			ClientID:          "test-id",
			ClientSecret:      "test-secret",
			LoginSessionsHost: "login.example.com",
			SecretsDir:        t.TempDir(),
			GoogleADCPolicy:   auth.GoogleADCNever,
		},
	})
	if !errors.Is(err, auth.ErrLoginRequired) {
		t.Fatalf("GoogleADCNever err = %v, want %v", err, auth.ErrLoginRequired)
	}
}
