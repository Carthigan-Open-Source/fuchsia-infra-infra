// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maruel/subcommands"

	"go.fuchsia.dev/infra/rbetree"
	"go.fuchsia.dev/infra/rbetree/rbetreetest"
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
