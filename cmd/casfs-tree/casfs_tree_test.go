// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	casFlags := []string{"-rbe-instance", "projects/p/instances/i", "-rbe-service", cas.Addr, "-insecure"}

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
		"-allow-external-symlinks", "-json-output", summary}, casFlags...)...)
	var res rbetree.PushResult
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	if res.TreeDigest.String() != digest || res.Files != 5 || res.Symlinks != 1 {
		t.Fatalf("push summary %+v, stdout %q", res, digest)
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
	got := runCLI(t, recordStub, append([]string{"materialize", "-dir", dest, "-digest", digest, "-eager", "*.ninja",
		"-eager", ".ninja_deps", "-allow-external-symlinks", "-clamp-mtime", clamp, "-workers", "4"}, casFlags...)...)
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
	runCLI(t, noXattrs, append([]string{"materialize", "-dir", dest, "-digest", digest, "-eager", "*",
		"-allow-external-symlinks"}, casFlags...)...)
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
	casFlags := []string{"-rbe-instance", "projects/p/instances/i", "-rbe-service", cas.Addr, "-insecure"}

	summary := filepath.Join(t.TempDir(), "push_xattr.json")
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-trust-reproxy-xattr", "-json-output", summary}, casFlags...)...)
	var res rbetree.PushResult
	if raw, err := os.ReadFile(summary); err != nil || json.Unmarshal(raw, &res) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	// 2 xattr-resolved files (remote.o + local_rbe.o), 1 hashed file (args.gn);
	// uploaded = local_rbe.o + args.gn + tree manifest = 3 blobs (remote.o skipped).
	if res.VirtualStubCount != 2 || res.LocalFileCount != 1 || res.UploadedBlobs != 3 {
		t.Fatalf("push -trust-reproxy-xattr summary = %+v", res)
	}

	outDir := filepath.Join(t.TempDir(), "mat")
	runCLI(t, nil, append([]string{"materialize", "-dir", outDir, "-digest", digest, "-eager", "*"}, casFlags...)...)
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

func TestPushAndMaterializeByKey(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod")
	}
	cas := rbetreetest.NewCAS(t, false)
	const instance = "projects/p/instances/i"
	connFlags := []string{"-rbe-service", cas.Addr, "-insecure"}
	pushFlags := append([]string{"-rbe-instance", instance}, connFlags...)
	ciIndex, devIndex := "file://"+t.TempDir(), "file://"+t.TempDir()
	const key = "gi/0123abcd/fuchsia.x64"

	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule cc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-index", devIndex, "-key", key, "-key", "latest/fuchsia.x64"}, pushFlags...)...)
	raw, err := os.ReadFile(filepath.Join(strings.TrimPrefix(devIndex, "file://"), key))
	if want := `{"tree_digest":"` + digest + `","rbe_instance":"` + instance + `"}` + "\n"; err != nil || string(raw) != want {
		t.Fatalf("index entry = %q, %v; want %q", raw, err, want)
	}

	// The key is found in the second index after the first doesn't have it, and the
	// tree is read from the RBE instance recorded there.
	dest := filepath.Join(t.TempDir(), "out")
	summaryPath := filepath.Join(t.TempDir(), "materialize.json")
	got := runCLI(t, nil, append([]string{"materialize", "-dir", dest, "-key", key, "-index", ciIndex, "-index", devIndex, "-eager", "*",
		"-json-output", summaryPath}, connFlags...)...)
	if got != digest {
		t.Fatalf("materialize -key printed %q, want %q", got, digest)
	}
	var summary materializeSummary
	if raw, err := os.ReadFile(summaryPath); err != nil || json.Unmarshal(raw, &summary) != nil {
		t.Fatalf("reading -json-output: %v", err)
	}
	if summary.TreeDigest.String() != digest || summary.Index != devIndex || summary.RBEInstance != instance ||
		summary.Files != 1 || summary.FileBytes != int64(len("rule cc\n")) || summary.RelocatedFiles != 0 || summary.DurationSeconds <= 0 {
		t.Errorf("materialize -json-output = %+v", summary)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "build.ninja")); err != nil || string(data) != "rule cc\n" {
		t.Fatalf("build.ninja = %q, %v", data, err)
	}
	if got := runCLI(t, nil, append([]string{"materialize", "-dir", filepath.Join(t.TempDir(), "o"), "-key", "latest/fuchsia.x64",
		"-index", devIndex, "-eager", "*"}, connFlags...)...); got != digest {
		t.Fatalf("second key resolved to %q, want %q", got, digest)
	}

	listPath := filepath.Join(t.TempDir(), "list.json")
	if got := runCLI(t, nil, "list", "-index", devIndex); got != key+"\nlatest/fuchsia.x64" {
		t.Errorf("list printed %q", got)
	}
	if got := runCLI(t, nil, "list", "-index", devIndex, "-prefix", "gi/", "-json-output", listPath); got != key {
		t.Errorf("list -prefix gi/ printed %q", got)
	}
	if raw, err := os.ReadFile(listPath); err != nil || string(raw) != "{\n  \"keys\": [\n    \""+key+"\"\n  ]\n}\n" {
		t.Errorf("list -json-output = %q, %v", raw, err)
	}
	if got := runCLI(t, nil, "list", "-index", ciIndex, "-json-output", listPath); got != "" {
		t.Errorf("list of an empty index printed %q", got)
	}
	if raw, err := os.ReadFile(listPath); err != nil || string(raw) != "{\n  \"keys\": []\n}\n" {
		t.Errorf("list -json-output of an empty index = %q, %v", raw, err)
	}

	// Republishing the same tree is quiet; publishing a different one warns.
	pushStderr := func() string {
		var out, errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = &out, &errOut
		if rc := subcommands.Run(app, append([]string{"push", "-dir", src, "-index", devIndex, "-key", key}, pushFlags...)); rc != 0 {
			t.Fatalf("push: rc=%d stderr=%s", rc, errOut.String())
		}
		return errOut.String()
	}
	if stderr := pushStderr(); stderr != "" {
		t.Errorf("republishing the same tree printed %q", stderr)
	}
	if err := os.WriteFile(filepath.Join(src, "build.ninja"), []byte("rule ld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stderr := pushStderr(); !strings.Contains(stderr, "warning: \""+key+"\" in "+devIndex+" was "+digest+" in "+instance) {
		t.Errorf("publishing a different tree printed %q, want a warning", stderr)
	}

	for _, args := range [][]string{
		append([]string{"push", "-dir", src, "-key", key}, pushFlags...),                             // -key without -index
		append([]string{"push", "-dir", src, "-index", devIndex}, pushFlags...),                      // -index without -key
		append([]string{"push", "-dir", src, "-index", devIndex, "-key", "/a"}, pushFlags...),        // invalid key
		append([]string{"push", "-dir", src}, connFlags...),                                          // no -rbe-instance
		append([]string{"materialize", "-dir", dest, "-key", key}, connFlags...),                     // -key without -index
		append([]string{"materialize", "-dir", dest, "-key", key, "-index", devIndex}, pushFlags...), // -key with -rbe-instance
		append([]string{"materialize", "-dir", dest, "-digest", digest}, connFlags...),               // -digest without -rbe-instance
		append([]string{"materialize", "-dir", dest, "-digest", digest, "-index", devIndex}, pushFlags...),
		append([]string{"materialize", "-dir", dest, "-key", key, "-digest", digest, "-index", devIndex}, connFlags...),
		{"list"}, // no -index
	} {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		if rc := subcommands.Run(app, args); rc != 1 {
			t.Errorf("%v: rc=%d, want 1", args, rc)
		}
	}
	// Nothing published under the key: a distinct exit code, so callers can fall back.
	var errOut bytes.Buffer
	app := getApplication()
	app.out, app.errOut = io.Discard, &errOut
	if rc := subcommands.Run(app, append([]string{"materialize", "-dir", dest, "-key", "missing", "-index", ciIndex, "-index", devIndex}, connFlags...)); rc != 3 {
		t.Errorf("materialize of a missing key: rc=%d, want 3 (stderr %q)", rc, errOut.String())
	}
}

// Not parallel: it sets environment variables for the bare -relocate NAME form.
func TestPushAndMaterializeRelocatable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs mknod and nanosecond lutimes")
	}
	cas := rbetreetest.NewCAS(t, false)
	casFlags := []string{"-rbe-service", cas.Addr, "-rbe-instance", "projects/test/instances/default", "-insecure"}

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
	digest := runCLI(t, nil, append([]string{"push", "-dir", src, "-allow-external-symlinks", "-json-output", summary,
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
	runCLI(t, recordStub, append([]string{"materialize", "-dir", dest, "-digest", digest, "-allow-external-symlinks",
		"-relocate", "FUCHSIA_DIR=/c/fuchsia", "-relocate", "FUCHSIA_BUILD_DIR", "-json-output", matSummary}, casFlags...)...)
	var matRes materializeSummary
	if raw, err := os.ReadFile(matSummary); err != nil || json.Unmarshal(raw, &matRes) != nil || matRes.RelocatedFiles != 3 || matRes.Index != "" ||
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
		{"push", "-dir", src, "-relocate", "WS=relative"},
		{"push", "-dir", src, "-relocate", "=/ws"},
		{"push", "-dir", src, "-relocate", "CASFS_TREE_TEST_UNSET_VARIABLE"},
		{"push", "-dir", src, "-relocate", "WS=/a", "-relocate", "WS=/b"},
		{"push", "-dir", src, "-relocatable-exclude", "*.map"},
		{"materialize", "-dir", dest, "-digest", digest, "-relocate", "FUCHSIA_DIR=relative"},
	} {
		var errOut bytes.Buffer
		app := getApplication()
		app.out, app.errOut = io.Discard, &errOut
		if rc := subcommands.Run(app, append(bad, casFlags...)); rc == 0 {
			t.Errorf("%v succeeded, want failure", bad)
		}
	}
	// Every name the tree records must be given.
	var errOut bytes.Buffer
	app := getApplication()
	app.out, app.errOut = io.Discard, &errOut
	if rc := subcommands.Run(app, append([]string{"materialize", "-dir", filepath.Join(t.TempDir(), "o"), "-digest", digest,
		"-allow-external-symlinks", "-relocate", "FUCHSIA_DIR=/c/fuchsia"}, casFlags...)); rc != 1 || !strings.Contains(errOut.String(), "FUCHSIA_BUILD_DIR") {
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
