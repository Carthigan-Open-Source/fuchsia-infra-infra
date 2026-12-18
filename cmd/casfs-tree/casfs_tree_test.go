// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/rbetree"
	"go.fuchsia.dev/infra/rbetree/rbetreetest"
	"golang.org/x/sys/unix"
)

func TestParseClampMtime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 5, 7, 30, 0, 987654321, time.UTC)
	want := time.Date(2026, 11, 5, 7, 8, 9, 123456789, time.UTC)
	for _, in := range []string{"2026-11-05T07:08:09.123456789Z", "2026-11-05T02:08:09.123456789-05:00",
		"@1793862489.123456789", "1793862489123456789"} {
		if got, err := parseClampMtime(in, now); err != nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("parseClampMtime(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if got, err := parseClampMtime("@1793862489.5", now); err != nil || got.Nanosecond() != 500000000 {
		t.Errorf("parseClampMtime(@<sec>.5) = %v, %v", got, err)
	}
	if got, err := parseClampMtime("now", now); err != nil || !got.Equal(now) {
		t.Errorf("parseClampMtime(now) = %v, %v", got, err)
	}
	if got, err := parseClampMtime("", now); err != nil || got != nil {
		t.Errorf("parseClampMtime(\"\") = %v, %v; want nil", got, err)
	}
	for _, bad := range []string{"yesterday", "@1.1234567891", "@x"} {
		if _, err := parseClampMtime(bad, now); err == nil {
			t.Errorf("parseClampMtime(%q) succeeded, want error", bad)
		}
	}
}

// runCLI runs the app with args and returns its trimmed stdout.
func runCLI(t *testing.T, setXattr func(path, attr string, data []byte) error, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	app := getApplication()
	app.out, app.errOut, app.setXattr = &out, &errOut, setXattr
	if rc := subcommands.Run(app, args); rc != 0 {
		t.Fatalf("%v: rc=%d stderr=%s", args, rc, errOut.String())
	}
	return strings.TrimSpace(out.String())
}

func TestPushAndMaterialize(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	pushFlags := append([]string{"-rbe-instance", "projects/p/instances/i"}, connFlags...)
	manifestPath := filepath.Join(t.TempDir(), "dev", "out", "u1", "out.pb.zst")
	url := "file://" + manifestPath

	src := t.TempDir()
	files := map[string]string{
		"build.ninja": "subninja obj/a.ninja\n", "obj/a.ninja": "rule a\n", ".ninja_deps": "deps",
		"args.gn": "is_debug = false\n", "obj/foo.o": "elf", "gen/build/bazel/output_base/x": "excluded",
	}
	for rel, data := range files {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../../src/foo.cc", filepath.Join(src, "obj", "src.cc")); err != nil {
		t.Fatal(err)
	}

	summary := filepath.Join(t.TempDir(), "push.json")
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-exclude", "gen/build/bazel/output_base",
		"-allow-external-symlinks", "-url", url, "-json-output", summary}, pushFlags...)...)
	var res pushSummary
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if res.TreeDigest.String() != digest || res.Files != 5 || res.Symlinks != 1 || res.ManifestSHA256 != rbetree.SHA256Hex(manifest) ||
		res.ManifestBytes != int64(len(manifest)) || res.RBEInstance != "projects/p/instances/i" || !slices.Equal(res.URLs, []string{url}) {
		t.Fatalf("push summary %+v, stdout %q", res, digest)
	}
	// The manifest is self-contained: it records the RBE instance.
	if m, err := rbetree.UnmarshalManifest(manifest, rbetree.ValidateOptions{AllowExternalSymlinks: true}); err != nil || m.RBEInstance != "projects/p/instances/i" {
		t.Fatalf("manifest at -url: %q, %v", m.RBEInstance, err)
	}

	// Build-graph files are downloaded, everything else becomes a stub.
	dest := filepath.Join(t.TempDir(), "out")
	var mu sync.Mutex
	var stubs []string
	recordStub := func(p, _ string, _ []byte) error {
		mu.Lock()
		defer mu.Unlock()
		rel, err := filepath.Rel(dest, p)
		stubs = append(stubs, rel)
		return err
	}
	clamp := "2026-11-05T08:00:00.123456789Z"
	got := runCLI(t, recordStub, append([]string{"materialize", "-dir", dest, "-url", url, "-eager", "*.ninja",
		"-eager", ".ninja_deps", "-allow-external-symlinks", "-clamp-mtime", clamp, "-workers", "4"}, connFlags...)...)
	if got != digest {
		t.Fatalf("materialize printed %q, want %q", got, digest)
	}
	if strings.Join(stubs, " ") != "args.gn obj/foo.o" && strings.Join(stubs, " ") != "obj/foo.o args.gn" {
		t.Fatalf("stubs = %v, want args.gn and obj/foo.o", stubs)
	}
	wantClamp, _ := time.Parse(time.RFC3339Nano, clamp)
	for _, rel := range []string{"build.ninja", "obj/a.ninja", ".ninja_deps"} {
		data, err := os.ReadFile(filepath.Join(dest, rel))
		if err != nil || string(data) != files[rel] {
			t.Fatalf("%s = %q, %v; want %q", rel, data, err, files[rel])
		}
	}
	for _, rel := range []string{".", "args.gn", "obj", "obj/a.ninja", "obj/src.cc"} {
		fi, err := os.Lstat(filepath.Join(dest, rel))
		if err != nil || !fi.ModTime().Equal(wantClamp) {
			t.Fatalf("mtime(%s) = %v, %v; want %v", rel, fi.ModTime(), err, wantClamp)
		}
	}
	if _, err := os.Lstat(filepath.Join(dest, "gen/build/bazel/output_base")); !os.IsNotExist(err) {
		t.Fatalf("excluded directory was materialized: %v", err)
	}

	// -eager '*' downloads everything, so it works where casfs xattrs can't be set.
	dest = filepath.Join(t.TempDir(), "plain")
	noXattrs := func(string, string, []byte) error { return errors.New("not a casfs mount") }
	runCLI(t, noXattrs, append([]string{"materialize", "-dir", dest, "-url", url, "-eager", "*",
		"-allow-external-symlinks"}, connFlags...)...)
	if data, err := os.ReadFile(filepath.Join(dest, "obj/foo.o")); err != nil || string(data) != "elf" {
		t.Fatalf("obj/foo.o = %q, %v", data, err)
	}
}

func TestPushTrustReproxyXattr(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux user.* xattrs")
	}
	src := t.TempDir()
	remoteOut := filepath.Join(src, "remote.o")
	localOut := filepath.Join(src, "local_rbe.o")
	plainFile := filepath.Join(src, "args.gn")
	remoteBytes := []byte("already-in-cas")
	localBytes := []byte("stamped-locally-not-yet-in-cas")
	// Write placeholder bytes of the same length to remoteOut: its real blob is already
	// in CAS, so if push -trust-reproxy-xattr hashed remoteOut instead of trusting the
	// xattr, the tree would get the placeholder digest rather than remoteDigest.
	if err := os.WriteFile(remoteOut, bytes.Repeat([]byte("X"), len(remoteBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localOut, localBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainFile, []byte("is_debug = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remoteDigest := rbetree.DigestBytes(remoteBytes)
	localDigest := rbetree.DigestBytes(localBytes)
	if err := unix.Setxattr(remoteOut, rbetree.ReproxySHA256Xattr, []byte(remoteDigest.String()), 0); err != nil {
		t.Skipf("user.* xattrs not supported on TempDir (%v)", err)
	}
	if err := unix.Setxattr(localOut, rbetree.ReproxySHA256Xattr, []byte(localDigest.String()), 0); err != nil {
		t.Fatal(err)
	}

	cas := rbetreetest.NewCAS(t, false)
	cas.Put(remoteBytes)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	url := "file://" + filepath.Join(t.TempDir(), "m.pb.zst")

	summary := filepath.Join(t.TempDir(), "push_xattr.json")
	runCLI(t, nil, append([]string{"push", "-dir", src, "-trust-reproxy-xattr", "-url", url, "-json-output", summary,
		"-rbe-instance", "projects/p/instances/i"}, connFlags...)...)
	var res rbetree.PushResult
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	// 2 xattr-resolved files (remote.o + local_rbe.o), 1 hashed file (args.gn);
	// uploaded = local_rbe.o + args.gn = 2 blobs (remote.o skipped).
	if res.VirtualStubCount != 2 || res.LocalFileCount != 1 || res.UploadedBlobs != 2 {
		t.Fatalf("push -trust-reproxy-xattr summary = %+v", res)
	}

	outDir := filepath.Join(t.TempDir(), "mat")
	runCLI(t, nil, append([]string{"materialize", "-dir", outDir, "-url", url, "-eager", "*"}, connFlags...)...)
	for name, want := range map[string]string{"remote.o": string(remoteBytes), "local_rbe.o": string(localBytes)} {
		if got, err := os.ReadFile(filepath.Join(outDir, name)); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestAuthOptionsDefaultCredentialHelper(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "sso-cred-helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := defaultCredentialHelper
	t.Cleanup(func() { defaultCredentialHelper = old })

	defaultCredentialHelper = helper
	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "")
	if got := authOptions().CredentialHelper; got == nil || got.GetExec() != helper || got.GetDynamicOauthScopesFlag() != "-scopes" {
		t.Errorf("env unset, helper installed: CredentialHelper = %v, want exec %q with -scopes", got, helper)
	}

	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "/some/other/helper")
	if got := authOptions().CredentialHelper; got != nil {
		t.Errorf("env set: CredentialHelper = %v, want nil so luci/auth uses the env var", got)
	}

	t.Setenv("LUCI_AUTH_CREDENTIAL_HELPER", "")
	defaultCredentialHelper = filepath.Join(t.TempDir(), "missing")
	if got := authOptions().CredentialHelper; got != nil {
		t.Errorf("helper not installed: CredentialHelper = %v, want nil", got)
	}
}

func TestPushAndMaterializeByURL(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	const instance = "projects/p/instances/i"
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	pushFlags := append([]string{"-rbe-instance", instance}, connFlags...)
	idx := t.TempDir()
	root := "file://" + idx
	official := root + "/tbi/out/0123abcd/fuchsia.x64.pb.zst"
	staged := root + "/dev/out/lkgb-0123abcd-fuchsia.x64/fuchsia.x64.pb.zst"
	missing := root + "/tbi/out/fedc/fuchsia.x64.pb.zst"

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule cc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// One push writes the same manifest to every -url.
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-url", staged, "-url", official}, pushFlags...)...)
	a, errA := os.ReadFile(filepath.Join(idx, "dev/out/lkgb-0123abcd-fuchsia.x64/fuchsia.x64.pb.zst"))
	b, errB := os.ReadFile(filepath.Join(idx, "tbi/out/0123abcd/fuchsia.x64.pb.zst"))
	if errA != nil || errB != nil || !bytes.Equal(a, b) {
		t.Fatalf("manifests differ or are missing: %v, %v", errA, errB)
	}

	// The tree is found at the second URL after the first doesn't exist, and its
	// blobs are read from the RBE instance that the manifest records.
	dest := filepath.Join(t.TempDir(), "out")
	summaryPath := filepath.Join(t.TempDir(), "materialize.json")
	got := runCLI(t, nil, append([]string{"materialize", "-dir", dest, "-url", missing, "-url", official, "-eager", "*",
		"-json-output", summaryPath}, connFlags...)...)
	if got != digest {
		t.Fatalf("materialize printed %q, want %q", got, digest)
	}
	var summary materializeSummary
	if raw, err := os.ReadFile(summaryPath); err != nil || json.Unmarshal(raw, &summary) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	if summary.TreeDigest.String() != digest || summary.URL != official || summary.RBEInstance != instance ||
		summary.Files != 1 || summary.FileBytes != int64(len("rule cc\n")) || summary.RelocatedFiles != 0 || summary.DurationSeconds <= 0 {
		t.Errorf("materialize -json-output = %+v", summary)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "build.ninja")); err != nil || string(data) != "rule cc\n" {
		t.Fatalf("build.ninja = %q, %v", data, err)
	}

	listPath := filepath.Join(t.TempDir(), "list.json")
	if got := runCLI(t, nil, "list", "-url", root+"/"); got != staged+"\n"+official {
		t.Errorf("list printed %q", got)
	}
	if got := runCLI(t, nil, "list", "-url", root+"/tbi/out/0123abcd/", "-json-output", listPath); got != official {
		t.Errorf("list tbi/out/0123abcd/ printed %q", got)
	}
	if raw, err := os.ReadFile(listPath); err != nil || string(raw) != "{\n  \"urls\": [\n    \""+official+"\"\n  ]\n}\n" {
		t.Errorf("list -json-output = %q, %v", raw, err)
	}
	if got := runCLI(t, nil, "list", "-url", root+"/tbi/out/fedc/", "-json-output", listPath); got != "" {
		t.Errorf("list of an empty prefix printed %q", got)
	}
	if raw, err := os.ReadFile(listPath); err != nil || string(raw) != "{\n  \"urls\": []\n}\n" {
		t.Errorf("list -json-output of an empty prefix = %q, %v", raw, err)
	}

	// inspect prints the manifest as JSON with its directory tree resolved.
	inspected := runCLI(t, nil, "inspect", "-url", official)
	var gotManifest rbetree.Manifest
	if err := json.Unmarshal([]byte(inspected), &gotManifest); err != nil {
		t.Fatalf("inspect returned invalid JSON (%v):\n%s", err, inspected)
	}
	if gotManifest.RBEInstance != instance || gotManifest.Tree == nil {
		t.Fatalf("inspect = %+v, want RBEInstance %q and non-nil Tree", gotManifest, instance)
	}
	if len(gotManifest.Tree.Root.Files) != 1 || gotManifest.Tree.Root.Files[0].Name != "build.ninja" {
		t.Errorf("inspect tree root = %+v, want resolved build.ninja", gotManifest.Tree.Root)
	}

	// Rewriting the same manifest is quiet; replacing a different one warns.
	pushStderr := func() string {
		var out, errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = &out, &errOut
		if rc := subcommands.Run(app, append([]string{"push", "-dir", src, "-url", official}, pushFlags...)); rc != 0 {
			t.Fatalf("push: rc=%d stderr=%s", rc, errOut.String())
		}
		return errOut.String()
	}
	if stderr := pushStderr(); stderr != "" {
		t.Errorf("rewriting the same manifest printed %q", stderr)
	}
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule ld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stderr := pushStderr(); !strings.Contains(stderr, "warning: replaced a different manifest at "+official) {
		t.Errorf("writing a different manifest printed %q, want a warning", stderr)
	}

	for _, args := range [][]string{
		append([]string{"push", "-dir", src}, pushFlags...),                                     // no -url
		append([]string{"push", "-dir", src, "-url", root + "/a/../b.pb.zst"}, pushFlags...),    // invalid -url
		append([]string{"push", "-dir", src, "-url", "file://relative/a.pb.zst"}, pushFlags...), // relative file URL
		append([]string{"push", "-dir", src, "-url", official}, connFlags...),                   // no -rbe-instance
		append([]string{"materialize", "-dir", dest}, connFlags...),                             // no -url
		append([]string{"materialize", "-dir", dest, "-url", official}, pushFlags...),           // no -rbe-instance flag: the manifest records it
		{"list"},                          // no -url
		{"list", "-url", "s3://b/"},       // bad scheme
		{"inspect", "-url", root + "/x/"}, // not an object URL
	} {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		if rc := subcommands.Run(app, args); rc == 0 || rc == exitNoUsableTree {
			t.Errorf("%v: rc=%d, want a usage or error exit code", args, rc)
		}
	}
	// No manifest at any -url: a distinct exit code, so callers can fall back.
	var errOut bytes.Buffer
	app := getApplication()
	app.out, app.errOut = io.Discard, &errOut
	if rc := subcommands.Run(app, append([]string{"materialize", "-dir", dest, "-url", missing, "-url", root + "/tbi/out/fedc/core.x64.pb.zst"}, connFlags...)); rc != 3 {
		t.Errorf("materialize of missing manifests: rc=%d, want 3 (stderr %q)", rc, errOut.String())
	}
}

func TestPromote(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	pushFlags := []string{"-rbe-instance", "projects/p/instances/i", "-rbe-service", cas.Addr, "-insecure"}
	idx := t.TempDir()
	staged := "file://" + idx + "/dev/out/lkgb-0123abcd-x/x.pb.zst"
	official := "file://" + idx + "/tbi/out/0123abcd/x.pb.zst"
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule cc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(t.TempDir(), "push.json")
	runCLI(t, nil, append([]string{"push", "-dir", src, "-url", staged, "-json-output", summary}, pushFlags...)...)
	var pushed pushSummary
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &pushed) != nil {
		t.Fatalf("reading push -json-output: %v", err)
	}
	sha := pushed.ManifestSHA256

	run := func(args ...string) (int, string) {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		return subcommands.Run(app, append([]string{"promote"}, args...)), errOut.String()
	}
	// A wrong digest is refused, and nothing is written.
	if rc, stderr := run("-from", staged, "-to", official, "-sha256", strings.Repeat("0", 64)); rc != 1 || !strings.Contains(stderr, "want "+strings.Repeat("0", 64)) {
		t.Errorf("promote with a wrong digest: rc=%d stderr=%q", rc, stderr)
	}
	if _, err := os.Stat(filepath.Join(idx, "tbi/out/0123abcd/x.pb.zst")); !os.IsNotExist(err) {
		t.Fatalf("a refused promotion wrote the official manifest: %v", err)
	}
	// The right digest promotes the exact staged bytes.
	promoteJSON := filepath.Join(t.TempDir(), "promote.json")
	if got := runCLI(t, nil, "promote", "-from", staged, "-to", official, "-sha256", sha, "-json-output", promoteJSON); got != official {
		t.Errorf("promote printed %q, want %q", got, official)
	}
	a, _ := os.ReadFile(filepath.Join(idx, "dev/out/lkgb-0123abcd-x/x.pb.zst"))
	b, _ := os.ReadFile(filepath.Join(idx, "tbi/out/0123abcd/x.pb.zst"))
	if !bytes.Equal(a, b) {
		t.Fatal("official manifest differs from the staged one")
	}
	var ps promoteSummary
	if raw, err := os.ReadFile(promoteJSON); err != nil || json.Unmarshal(raw, &ps) != nil || !ps.Created || ps.SHA256 != sha ||
		ps.RBEInstance != "projects/p/instances/i" || ps.TreeDigest != pushed.TreeDigest {
		t.Errorf("promote -json-output = %+v, %v", ps, err)
	}
	// Promoting again is a no-op (a restarted coordinator).
	if rc, stderr := run("-from", staged, "-to", official, "-sha256", sha); rc != 0 || !strings.Contains(stderr, "already holds this manifest") {
		t.Errorf("repeated promote: rc=%d stderr=%q", rc, stderr)
	}
	// A different manifest never replaces an official one.
	other := "file://" + idx + "/dev/out/lkgb-0123abcd-x-2/x.pb.zst"
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule ld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCLI(t, nil, append([]string{"push", "-dir", src, "-url", other, "-json-output", summary}, pushFlags...)...)
	var pushed2 pushSummary
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &pushed2) != nil {
		t.Fatalf("reading push -json-output: %v", err)
	}
	if rc, stderr := run("-from", other, "-to", official, "-sha256", pushed2.ManifestSHA256); rc != 1 || !strings.Contains(stderr, "different manifest already exists") {
		t.Errorf("promote over a different manifest: rc=%d stderr=%q", rc, stderr)
	}
	// Bytes that hash right but aren't a manifest are refused.
	junk := filepath.Join(idx, "dev/out/junk/x.pb.zst")
	os.MkdirAll(filepath.Dir(junk), 0o755)
	os.WriteFile(junk, []byte("not a manifest"), 0o644)
	if rc, stderr := run("-from", "file://"+junk, "-to", "file://"+idx+"/tbi/out/fedc/x.pb.zst", "-sha256", rbetree.SHA256Hex([]byte("not a manifest"))); rc != 1 || !strings.Contains(stderr, "invalid manifest") {
		t.Errorf("promote of junk: rc=%d stderr=%q", rc, stderr)
	}
	for _, args := range [][]string{
		{"-to", official, "-sha256", sha},                                   // no -from
		{"-from", staged, "-sha256", sha},                                   // no -to
		{"-from", staged, "-to", official},                                  // no -sha256
		{"-from", staged, "-to", official, "-sha256", strings.ToUpper(sha)}, // not lowercase
		{"-from", staged, "-to", staged, "-sha256", sha},                    // same URL
		{"-from", "file://" + idx + "/missing.pb.zst", "-to", "file://" + idx + "/tbi/out/m/x.pb.zst", "-sha256", sha},
	} {
		if rc, _ := run(args...); rc == 0 || rc == exitNoUsableTree {
			t.Errorf("promote %v: rc=%d, want an error", args, rc)
		}
	}
}

// Not parallel: it sets environment variables for the bare -relocate NAME form.
func TestPushAndMaterializeRelocatable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	casFlags := append([]string{"-rbe-instance", "projects/test/instances/default"}, connFlags...)
	url := "file://" + filepath.Join(t.TempDir(), "x.pb.zst")

	ws := t.TempDir()
	src := filepath.Join(ws, "out", "x")
	for rel, body := range map[string]string{
		"build.ninja":     "command = " + ws + "/prebuilt/gn -C " + src + "\n",
		"gen/config.txt":  "root=" + ws + "\n",
		"gen/plain.txt":   "no paths\n",
		"exe.unstripped":  "\x7fELF\x00" + ws + "\n",
		"exe.map":         "  " + ws + "/src/main.c\n",
		"gen/nested/a.sh": "#!/bin/sh\ncd " + src + "\n",
	} {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(src+"/gen", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUCHSIA_DIR", ws)
	summary := filepath.Join(t.TempDir(), "push.json")
	runCLI(t, nil, append([]string{"push", "-dir", src, "-allow-external-symlinks", "-url", url, "-json-output", summary,
		"-relocate", "FUCHSIA_DIR", "-relocate", "FUCHSIA_BUILD_DIR=" + src + "/", "-relocatable-exclude", "*.map"}, casFlags...)...)
	var res rbetree.PushResult
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	if diff := cmp.Diff([]rbetree.RelocationSkip{{Path: "exe.unstripped", Reason: "binary"}}, res.RelocationSkipped); diff != "" || res.RelocationSkippedCount != 1 {
		t.Errorf("push relocation_skipped diff (-want +got):\n%s (count %d)", diff, res.RelocationSkippedCount)
	}
	if res.RelocationFiles != 3 || !maps.Equal(res.RelocationVars, map[string]string{"FUCHSIA_DIR": ws, "FUCHSIA_BUILD_DIR": src}) {
		t.Fatalf("push summary = %+v, want 3 relocation files and both variables", res)
	}
	matSummary := filepath.Join(t.TempDir(), "materialize.json")

	dest := filepath.Join(t.TempDir(), "out")
	var mu sync.Mutex
	stubs := map[string]bool{}
	recordStub := func(p, _ string, _ []byte) error {
		rel, err := filepath.Rel(dest, p)
		mu.Lock()
		stubs[filepath.ToSlash(rel)] = true
		mu.Unlock()
		return err
	}
	t.Setenv("FUCHSIA_BUILD_DIR", "/c/fuchsia/out/y")
	runCLI(t, recordStub, append([]string{"materialize", "-dir", dest, "-url", url, "-allow-external-symlinks",
		"-relocate", "FUCHSIA_DIR=/c/fuchsia", "-relocate", "FUCHSIA_BUILD_DIR", "-json-output", matSummary}, connFlags...)...)
	var matRes materializeSummary
	if raw, err := os.ReadFile(matSummary); err != nil || json.Unmarshal(raw, &matRes) != nil || matRes.RelocatedFiles != 3 || matRes.URL != url ||
		matRes.RelocationVars["FUCHSIA_BUILD_DIR"] != src {
		t.Errorf("materialize -json-output = %+v, %v; want 3 relocated files", matRes, err)
	}
	if got, err := os.Readlink(filepath.Join(dest, "link")); err != nil || got != "/c/fuchsia/out/y/gen" {
		t.Errorf("Readlink(link) = %q, %v", got, err)
	}
	for rel, want := range map[string]string{
		"build.ninja":     "command = /c/fuchsia/prebuilt/gn -C /c/fuchsia/out/y\n",
		"gen/config.txt":  "root=/c/fuchsia\n",
		"gen/nested/a.sh": "#!/bin/sh\ncd /c/fuchsia/out/y\n",
	} {
		if got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel))); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
	for _, rel := range []string{"gen/plain.txt", "exe.unstripped", "exe.map"} {
		if !stubs[rel] {
			t.Errorf("%s should be a stub; stubs = %v", rel, stubs)
		}
	}

	for _, bad := range [][]string{
		append([]string{"push", "-dir", src, "-url", url, "-relocate", "WS=relative"}, casFlags...),
		append([]string{"push", "-dir", src, "-url", url, "-relocate", "=/ws"}, casFlags...),
		append([]string{"push", "-dir", src, "-url", url, "-relocate", "CASFS_TREE_TEST_UNSET_VARIABLE"}, casFlags...),
		append([]string{"push", "-dir", src, "-url", url, "-relocate", "WS=/a", "-relocate", "WS=/b"}, casFlags...),
		append([]string{"push", "-dir", src, "-url", url, "-relocatable-exclude", "*.map"}, casFlags...),
		append([]string{"materialize", "-dir", dest, "-url", url, "-relocate", "FUCHSIA_DIR=relative"}, connFlags...),
	} {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		if rc := subcommands.Run(app, bad); rc == 0 {
			t.Errorf("%v succeeded, want failure", bad)
		}
	}
	// Every name the tree records must be given.
	var errOut bytes.Buffer
	app := getApplication()
	app.out, app.errOut = io.Discard, &errOut
	if rc := subcommands.Run(app, append([]string{"materialize", "-dir", filepath.Join(t.TempDir(), "o"), "-url", url,
		"-allow-external-symlinks", "-relocate", "FUCHSIA_DIR=/c/fuchsia"}, connFlags...)); rc != 1 || !strings.Contains(errOut.String(), "FUCHSIA_BUILD_DIR") {
		t.Errorf("materialize without FUCHSIA_BUILD_DIR: rc=%d, stderr %q", rc, errOut.String())
	}
}

func TestSkippedSummary(t *testing.T) {
	t.Parallel()
	skipped := []rbetree.RelocationSkip{{Path: "a", Reason: "binary"}, {Path: "b", Reason: "binary"}}
	if got, want := skippedSummary(skipped), "2 binary files contain relocation paths but won't be rewritten: a, b"; got != want {
		t.Errorf("skippedSummary = %q, want %q", got, want)
	}
	for _, p := range []string{"c", "d", "e", "f"} {
		skipped = append(skipped, rbetree.RelocationSkip{Path: p, Reason: "binary"})
	}
	if got := skippedSummary(skipped); !strings.HasPrefix(got, "6 binary files") || strings.Contains(got, ", f") || !strings.HasSuffix(got, "e, ...; see -json-output for all") {
		t.Errorf("skippedSummary(6 files) = %q", got)
	}
}

func TestPushInspectMaterializeHardlinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs Linux hardlinks and mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	url := "file://" + filepath.Join(t.TempDir(), "tree.pb.zst")

	src := t.TempDir()
	binPath := filepath.Join(src, "exe.unstripped", "foo")
	bidPath := filepath.Join(src, ".build-id", "aa", "1111.debug")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(bidPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte("\x7fELFbinary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(binPath, bidPath); err != nil {
		t.Fatal(err)
	}

	runCLI(t, nil, append([]string{"push", "-dir", src, "-rbe-instance", "projects/p/instances/i", "-url", url}, connFlags...)...)

	inspected := runCLI(t, nil, "inspect", "-url", url)
	if !strings.Contains(inspected, `"hardlink_group"`) {
		t.Fatalf("inspect output missing hardlink_group:\n%s", inspected)
	}

	dest := filepath.Join(t.TempDir(), "out")
	var xattrCount int
	var mu sync.Mutex
	setXattr := func(path, attr string, data []byte) error {
		mu.Lock()
		xattrCount++
		mu.Unlock()
		return nil
	}
	runCLI(t, setXattr, append([]string{"materialize", "-dir", dest, "-url", url}, connFlags...)...)

	fi1, err := os.Lstat(filepath.Join(dest, ".build-id/aa/1111.debug"))
	if err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Lstat(filepath.Join(dest, "exe.unstripped/foo"))
	if err != nil {
		t.Fatal(err)
	}
	st1, st2 := fi1.Sys().(*syscall.Stat_t), fi2.Sys().(*syscall.Stat_t)
	if st1.Dev != st2.Dev || st1.Ino != st2.Ino || st1.Nlink != 2 || st2.Nlink != 2 {
		t.Fatalf("materialized pair not hardlinked: (%d,%d,nl=%d) vs (%d,%d,nl=%d)", st1.Dev, st1.Ino, st1.Nlink, st2.Dev, st2.Ino, st2.Nlink)
	}
	if xattrCount != 1 {
		t.Errorf("setXattr called %d times, want 1 (canonical stub only)", xattrCount)
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	pushFlags := append([]string{"-rbe-instance", "projects/p/instances/i"}, connFlags...)

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "args.gn"), []byte("is_debug = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := t.TempDir()
	staged := "file://" + idx + "/dev/out/b1/x64.pb.zst"
	official := "file://" + idx + "/tbi/out/r1/x64.pb.zst"

	wantMeta := map[string]any{
		"schema_version": float64(1),
		"args_gn":        "is_debug = false\n",
		"fx_config": map[string]any{
			"build-rbe-mode": "cloudtop",
		},
		"tags": []any{"x64", "eng"},
	}
	metaFile := filepath.Join(t.TempDir(), "meta.json")
	metaBytes, err := json.Marshal(wantMeta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metaFile, metaBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// push -metadata-file embeds metadata in the manifest and emits it in -json-output.
	pushJSON := filepath.Join(t.TempDir(), "push.json")
	runCLI(t, nil, append([]string{"push", "-dir", src, "-url", staged, "-metadata-file", metaFile, "-json-output", pushJSON}, pushFlags...)...)
	var pushed pushSummary
	if raw, err := os.ReadFile(pushJSON); err != nil || json.Unmarshal(raw, &pushed) != nil {
		t.Fatalf("reading push -json-output: %v", err)
	}
	if diff := cmp.Diff(wantMeta, pushed.Metadata); diff != "" {
		t.Fatalf("push metadata diff (-want +got):\n%s", diff)
	}

	// inspect includes metadata; inspect -metadata-only prints just the JSON object.
	if got := runCLI(t, nil, "inspect", "-url", staged); !strings.Contains(got, `"metadata"`) || !strings.Contains(got, `"cloudtop"`) {
		t.Errorf("inspect output missing metadata:\n%s", got)
	}
	metaOnly := runCLI(t, nil, "inspect", "-url", staged, "-metadata-only")
	var gotMeta map[string]any
	if err := json.Unmarshal([]byte(metaOnly), &gotMeta); err != nil {
		t.Fatalf("inspect -metadata-only invalid JSON (%v): %q", err, metaOnly)
	}
	if diff := cmp.Diff(wantMeta, gotMeta); diff != "" {
		t.Fatalf("inspect -metadata-only diff (-want +got):\n%s", diff)
	}

	// promote preserves metadata and reports it in -json-output.
	promoteJSON := filepath.Join(t.TempDir(), "promote.json")
	runCLI(t, nil, "promote", "-from", staged, "-to", official, "-sha256", pushed.ManifestSHA256, "-json-output", promoteJSON)
	var promoted promoteSummary
	if raw, err := os.ReadFile(promoteJSON); err != nil || json.Unmarshal(raw, &promoted) != nil {
		t.Fatalf("reading promote -json-output: %v", err)
	}
	if diff := cmp.Diff(wantMeta, promoted.Metadata); diff != "" {
		t.Fatalf("promote metadata diff (-want +got):\n%s", diff)
	}

	// materialize reports metadata in -json-output.
	matJSON := filepath.Join(t.TempDir(), "materialize.json")
	dest := filepath.Join(t.TempDir(), "out")
	runCLI(t, nil, append([]string{"materialize", "-dir", dest, "-url", official, "-eager", "*", "-json-output", matJSON}, connFlags...)...)
	var materialized materializeSummary
	if raw, err := os.ReadFile(matJSON); err != nil || json.Unmarshal(raw, &materialized) != nil {
		t.Fatalf("reading materialize -json-output: %v", err)
	}
	if diff := cmp.Diff(wantMeta, materialized.Metadata); diff != "" {
		t.Fatalf("materialize metadata diff (-want +got):\n%s", diff)
	}

	// Without -metadata-file (or with an empty object {}), metadata is omitted from
	// summaries and inspect -metadata-only prints {}.
	emptyMetaFile := filepath.Join(t.TempDir(), "empty.json")
	if err := os.WriteFile(emptyMetaFile, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	noMetaURL := "file://" + idx + "/dev/out/b2/nometa.pb.zst"
	noMetaJSON := filepath.Join(t.TempDir(), "nometa_push.json")
	runCLI(t, nil, append([]string{"push", "-dir", src, "-url", noMetaURL, "-metadata-file", emptyMetaFile, "-json-output", noMetaJSON}, pushFlags...)...)
	if raw, err := os.ReadFile(noMetaJSON); err != nil || strings.Contains(string(raw), `"metadata"`) {
		t.Errorf("empty metadata should be omitted from push -json-output: %q, %v", raw, err)
	}
	if got := runCLI(t, nil, "inspect", "-url", noMetaURL, "-metadata-only"); got != "{}" {
		t.Errorf("inspect -metadata-only without metadata = %q, want {}", got)
	}

	// Invalid -metadata-file inputs fail fast before pushing.
	badDir := t.TempDir()
	badFiles := map[string][]byte{
		"syntax.json":   []byte(`{"a":`),
		"array.json":    []byte(`[1, 2, 3]`),
		"null.json":     []byte(`null`),
		"trailing.json": []byte(`{"a":1} {"b":2}`),
		"oversize.json": []byte(`{"k":"` + strings.Repeat("x", rbetree.MaxMetadataBytes) + `"}`),
	}
	var badPaths []string
	badPaths = append(badPaths, filepath.Join(badDir, "missing.json"))
	for name, content := range badFiles {
		p := filepath.Join(badDir, name)
		if err := os.WriteFile(p, content, 0o644); err != nil {
			t.Fatal(err)
		}
		badPaths = append(badPaths, p)
	}
	for _, p := range badPaths {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		args := append([]string{"push", "-dir", src, "-url", noMetaURL, "-metadata-file", p}, pushFlags...)
		if rc := subcommands.Run(app, args); rc == 0 {
			t.Errorf("push -metadata-file %s succeeded, want error", filepath.Base(p))
		}
	}
}

func TestMaterializeManifestSHA256(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	pushFlags := append([]string{"-rbe-instance", "projects/p/instances/i"}, connFlags...)

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "args.gn"), []byte("is_debug = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := t.TempDir()
	url1 := "file://" + idx + "/dev/out/b1/fuchsia.x64.pb.zst"
	url2 := "file://" + idx + "/dev/out/b2/fuchsia.x64.pb.zst"
	summaryPath := filepath.Join(t.TempDir(), "push.json")
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-url", url1, "-json-output", summaryPath}, pushFlags...)...)
	var pushed pushSummary
	if raw, err := os.ReadFile(summaryPath); err != nil || json.Unmarshal(raw, &pushed) != nil {
		t.Fatalf("reading push -json-output: %v", err)
	}
	goodSHA := pushed.ManifestSHA256
	wrongSHA := strings.Repeat("0", 64)
	if wrongSHA == goodSHA {
		wrongSHA = strings.Repeat("1", 64)
	}

	runMat := func(gcsEndpoint string, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut, app.gcsEndpoint = &out, &errOut, gcsEndpoint
		rc := subcommands.Run(app, append([]string{"materialize"}, args...))
		return rc, strings.TrimSpace(out.String()), errOut.String()
	}

	// Matching -manifest-sha256 succeeds on both fresh and non-empty dest dirs.
	destFresh := filepath.Join(t.TempDir(), "fresh")
	if rc, out, stderr := runMat("", append([]string{"-dir", destFresh, "-url", url1, "-manifest-sha256", goodSHA, "-eager", "*"}, connFlags...)...); rc != 0 || out != digest {
		t.Fatalf("materialize fresh with matching sha: rc=%d out=%q stderr=%q", rc, out, stderr)
	}
	destOverlay := t.TempDir()
	if err := os.WriteFile(filepath.Join(destOverlay, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc, out, stderr := runMat("", append([]string{"-dir", destOverlay, "-url", url1, "-manifest-sha256", goodSHA, "-eager", "*"}, connFlags...)...); rc != 0 || out != digest {
		t.Fatalf("materialize overlay with matching sha: rc=%d out=%q stderr=%q", rc, out, stderr)
	}

	// Mismatching -manifest-sha256 exits 3 and names expected vs actual on stderr.
	destBad := filepath.Join(t.TempDir(), "bad")
	if rc, _, stderr := runMat("", append([]string{"-dir", destBad, "-url", url1, "-manifest-sha256", wrongSHA, "-eager", "*"}, connFlags...)...); rc != exitNoUsableTree || !strings.Contains(stderr, wrongSHA) || !strings.Contains(stderr, goodSHA) {
		t.Fatalf("materialize mismatch fresh: rc=%d want %d; stderr=%q", rc, exitNoUsableTree, stderr)
	}
	if _, err := os.Lstat(destBad); !os.IsNotExist(err) {
		t.Errorf("destBad was created despite sha mismatch: %v", err)
	}
	// Overlay mismatch also exits 3 and leaves existing files untouched.
	destOverlayBad := t.TempDir()
	keepFile := filepath.Join(destOverlayBad, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rc, _, stderr := runMat("", append([]string{"-dir", destOverlayBad, "-url", url1, "-manifest-sha256", wrongSHA, "-eager", "*"}, connFlags...)...); rc != exitNoUsableTree || !strings.Contains(stderr, wrongSHA) || !strings.Contains(stderr, goodSHA) {
		t.Fatalf("materialize mismatch overlay: rc=%d want %d; stderr=%q", rc, exitNoUsableTree, stderr)
	}
	if got, err := os.ReadFile(keepFile); err != nil || string(got) != "precious" {
		t.Errorf("overlay keep.txt = %q, %v", got, err)
	}

	// Missing URL with valid -manifest-sha256 exits 3.
	if rc, _, stderr := runMat("", append([]string{"-dir", filepath.Join(t.TempDir(), "m"), "-url", url2, "-manifest-sha256", goodSHA}, connFlags...)...); rc != exitNoUsableTree {
		t.Fatalf("materialize missing with sha: rc=%d want %d; stderr=%q", rc, exitNoUsableTree, stderr)
	}

	// Invalid flag values or multiple -url flags exit 1 (not 3).
	for _, args := range [][]string{
		{"-dir", destBad, "-url", url1, "-url", url2, "-manifest-sha256", goodSHA}, // multiple -url
		{"-dir", destBad, "-url", url1, "-manifest-sha256", strings.ToUpper(goodSHA)},
		{"-dir", destBad, "-url", url1, "-manifest-sha256", goodSHA[:63]},
		{"-dir", destBad, "-url", url1, "-manifest-sha256", goodSHA + "a"},
		{"-dir", destBad, "-url", url1, "-manifest-sha256", strings.Repeat("z", 64)},
		{"-dir", destBad, "-url", url1, "-manifest-sha256", "not-a-sha"},
	} {
		if rc, _, stderr := runMat("", append(args, connFlags...)...); rc != 1 {
			t.Errorf("materialize %v: rc=%d, want 1 (stderr %q)", args, rc, stderr)
		}
	}

	// Verify gs:// URL via the in-memory GCS fake.
	gcs := rbetreetest.NewGCS(t)
	gcsURL := "gs://trees/dev/out/b1/fuchsia.x64.pb.zst"
	gIdx := rbetree.OpenIndex(rbetree.IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer gIdx.Close()
	manifestBytes, err := os.ReadFile(filepath.Join(idx, "dev/out/b1/fuchsia.x64.pb.zst"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gIdx.Write(context.Background(), gcsURL, manifestBytes); err != nil {
		t.Fatal(err)
	}
	if rc, out, stderr := runMat(gcs.Endpoint, append([]string{"-dir", filepath.Join(t.TempDir(), "gcs-ok"), "-url", gcsURL, "-manifest-sha256", goodSHA, "-eager", "*"}, connFlags...)...); rc != 0 || out != digest {
		t.Fatalf("materialize gs:// match: rc=%d out=%q stderr=%q", rc, out, stderr)
	}
	if rc, _, stderr := runMat(gcs.Endpoint, append([]string{"-dir", filepath.Join(t.TempDir(), "gcs-bad"), "-url", gcsURL, "-manifest-sha256", wrongSHA, "-eager", "*"}, connFlags...)...); rc != exitNoUsableTree || !strings.Contains(stderr, wrongSHA) || !strings.Contains(stderr, goodSHA) {
		t.Fatalf("materialize gs:// mismatch: rc=%d want %d; stderr=%q", rc, exitNoUsableTree, stderr)
	}
}

func TestCat(t *testing.T) {
	t.Parallel()
	runCat := func(gcsEndpoint string, args ...string) (int, []byte, string) {
		var out, errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut, app.gcsEndpoint = &out, &errOut, gcsEndpoint
		rc := subcommands.Run(app, append([]string{"cat"}, args...))
		return rc, out.Bytes(), errOut.String()
	}

	dir := t.TempDir()
	writeFile := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return "file://" + p
	}

	// Exact bytes (JSON without trailing newline, binary with NULs, empty file, exact 1 MiB).
	for name, data := range map[string][]byte{
		"catalog.json": []byte(`{"schema_version":1,"configs":{}}`),
		"binary.bin":   {0x00, 0x01, 0xff, 0xfe, '\r', '\n'},
		"empty.bin":    {},
		"exact1m.bin":  bytes.Repeat([]byte("z"), maxCatBytes),
	} {
		u := writeFile(name, data)
		rc, out, stderr := runCat("", "-url", u)
		if rc != 0 || !bytes.Equal(out, data) || stderr != "" {
			t.Fatalf("cat %s: rc=%d len(out)=%d (want %d) stderr=%q", name, rc, len(out), len(data), stderr)
		}
	}

	// Objects > 1 MiB are refused without writing to stdout.
	overURL := writeFile("over1m.bin", bytes.Repeat([]byte("x"), maxCatBytes+1))
	if rc, out, stderr := runCat("", "-url", overURL); rc != 1 || len(out) != 0 || !strings.Contains(stderr, "exceeds size limit") {
		t.Fatalf("cat >1MiB: rc=%d len(out)=%d stderr=%q", rc, len(out), stderr)
	}

	// Missing object exits 3 with a clear stderr message and empty stdout.
	missingURL := "file://" + filepath.Join(dir, "does-not-exist.json")
	if rc, out, stderr := runCat("", "-url", missingURL); rc != exitNoUsableTree || len(out) != 0 || !strings.Contains(stderr, missingURL) {
		t.Fatalf("cat missing: rc=%d want %d; len(out)=%d stderr=%q", rc, exitNoUsableTree, len(out), stderr)
	}

	// Usage / invalid URL errors exit 1 (not 3).
	for _, args := range [][]string{
		nil,
		{"-url", "file://" + dir + "/"},
		{"-url", "file://relative/a.json"},
		{"-url", "s3://bucket/obj"},
		{"-url", "file://" + filepath.Join(dir, "catalog.json"), "extra"},
	} {
		if rc, _, stderr := runCat("", args...); rc != 1 {
			t.Errorf("cat %v: rc=%d, want 1 (stderr %q)", args, rc, stderr)
		}
	}

	// Verify cat exposes the same credential flags as list.
	flagNames := func(cmd *subcommands.Command) map[string]bool {
		r := cmd.CommandRun()
		got := map[string]bool{}
		r.GetFlags().VisitAll(func(f *flag.Flag) { got[f.Name] = true })
		return got
	}
	listFlags := flagNames(cmdList())
	catFlags := flagNames(cmdCat())
	for _, credFlag := range []string{"cred-file", "act-as-account", "insecure"} {
		if !listFlags[credFlag] || !catFlags[credFlag] {
			t.Errorf("credential flag -%s: list=%v cat=%v, want both true", credFlag, listFlags[credFlag], catFlags[credFlag])
		}
	}

	// Verify gs:// via the in-memory GCS fake.
	gcs := rbetreetest.NewGCS(t)
	gIdx := rbetree.OpenIndex(rbetree.IndexOptions{GCSEndpoint: gcs.Endpoint, NoAuth: true})
	defer gIdx.Close()
	payload := []byte(`{"schema_version":1}`)
	gcsURL := "gs://trees/tbi/out/lkgb.8234599999.8234599399.json"
	if _, err := gIdx.Write(context.Background(), gcsURL, payload); err != nil {
		t.Fatal(err)
	}
	if rc, out, stderr := runCat(gcs.Endpoint, "-url", gcsURL, "-insecure"); rc != 0 || !bytes.Equal(out, payload) || stderr != "" {
		t.Fatalf("cat gs://: rc=%d out=%q stderr=%q", rc, out, stderr)
	}
	if rc, out, stderr := runCat(gcs.Endpoint, "-url", "gs://trees/tbi/out/missing.json", "-insecure"); rc != exitNoUsableTree || len(out) != 0 || !strings.Contains(stderr, "missing.json") {
		t.Fatalf("cat gs:// missing: rc=%d want %d; out=%q stderr=%q", rc, exitNoUsableTree, out, stderr)
	}
	overGCS := "gs://trees/tbi/out/huge.json"
	if _, err := gIdx.Write(context.Background(), overGCS, bytes.Repeat([]byte("y"), maxCatBytes+1)); err != nil {
		t.Fatal(err)
	}
	if rc, out, stderr := runCat(gcs.Endpoint, "-url", overGCS, "-insecure"); rc != 1 || len(out) != 0 || !strings.Contains(stderr, "exceeds size limit") {
		t.Fatalf("cat gs:// >1MiB: rc=%d len(out)=%d stderr=%q", rc, len(out), stderr)
	}
}
