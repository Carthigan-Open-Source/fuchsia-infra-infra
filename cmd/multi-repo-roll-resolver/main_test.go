// Copyright 2025 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestParseFooter(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		msg    string
		footer string
		want   []string
	}{
		{
			name:   "single footer",
			msg:    "[foo] A commit\n\nbody line 1\nbody line 2\n\nFooter: value",
			footer: "Footer",
			want:   []string{"value"},
		},
		{
			name:   "multiple footers same type",
			msg:    "[foo] A commit\n\nFooter: value1\nFooter: value2",
			footer: "Footer",
			want:   []string{"value1", "value2"},
		},
		{
			name:   "no footer",
			msg:    "[foo] A commit\n\nbody line 1",
			footer: "Footer",
			want:   []string{},
		},
		{
			name:   "empty message",
			msg:    "",
			footer: "Footer",
			want:   []string{},
		},
		{
			name:   "footer not in last paragraph",
			msg:    "[foo] A commit\nFooter: value1\n\nbody line 1\n\nFooter: value2",
			footer: "Footer",
			want:   []string{"value2"},
		},
		{
			name:   "multiple paragraphs, footer only in last",
			msg:    "[foo] A commit\n\nParagraph one\n\nParagraph two line 1\nParagraph two line 2\nFooter: last paragraph value",
			footer: "Footer",
			want:   []string{"last paragraph value"},
		},
		{
			name:   "multiple footers with different keys",
			msg:    "[foo] A commit\n\nReviewed-by: Name One <one@example.com>\nFooter: value1\nReviewed-by: Name Two <two@example.com>",
			footer: "Reviewed-by",
			want:   []string{"Name One <one@example.com>", "Name Two <two@example.com>"},
		},
		{
			name:   "footer with empty value",
			msg:    "[foo] A commit\n\nFooter:",
			footer: "Footer",
			want:   []string{""},
		},
		{
			name:   "footer with value containing colon",
			msg:    "[foo] A commit\n\nFooter: http://example.com",
			footer: "Footer",
			want:   []string{"http://example.com"},
		},
		{
			name:   "message ending with a blank line before footer",
			msg:    "Subject\n\nBody\n\nFooter: value\n",
			footer: "Footer",
			want:   []string{"value"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parseFooter(tc.msg, tc.footer)
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("parseFooter() diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestParseRemoteURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{
			name: "canonical https URL",
			raw:  "https://fuchsia.googlesource.com/fuchsia",
			want: "https://fuchsia.googlesource.com/fuchsia",
		},
		{
			name: "strips /a/, trailing slash, and .git",
			raw:  "https://fuchsia.googlesource.com/a/third_party/mkbootimg.git/",
			want: "https://fuchsia.googlesource.com/third_party/mkbootimg",
		},
		{
			name: "strips trailing slash",
			raw:  "https://fuchsia.googlesource.com/integration/",
			want: "https://fuchsia.googlesource.com/integration",
		},
		{
			name: "lowercases host",
			raw:  "https://FUCHSIA.googlesource.com/fuchsia",
			want: "https://fuchsia.googlesource.com/fuchsia",
		},
		{
			name:    "rejects schemeless URL",
			raw:     "fuchsia.googlesource.com/integration",
			wantErr: true,
		},
		{
			name:    "rejects sso scheme",
			raw:     "sso://turquoise-internal/integration",
			wantErr: true,
		},
		{
			name:    "rejects missing repo path",
			raw:     "https://fuchsia.googlesource.com/",
			wantErr: true,
		},
		{
			name:    "rejects auth prefix without repo path",
			raw:     "https://fuchsia.googlesource.com/a/",
			wantErr: true,
		},
		{
			name:    "rejects auth prefix with only .git",
			raw:     "https://fuchsia.googlesource.com/a/.git",
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseRemoteURL(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseRemoteURL(%q) = %q, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRemoteURL(%q) unexpected error: %v", tc.raw, err)
			}
			if got.String() != tc.want {
				t.Errorf("parseRemoteURL(%q) = %q, want %q", tc.raw, got.String(), tc.want)
			}
		})
	}
}

func TestParseCLIInputs(t *testing.T) {
	t.Parallel()

	t.Run("rejects -dest-branch without -dest-repo", func(t *testing.T) {
		t.Parallel()
		_, _, err := parseCLIInputs(
			flags{branch: "main", destBranch: "releases/f1"},
			[]string{"https://example.googlesource.com/foo,old,new"},
		)
		if err == nil {
			t.Fatal("expected error for -dest-branch without -dest-repo")
		}
	})

	t.Run("rejects schemeless -dest-repo", func(t *testing.T) {
		t.Parallel()
		_, _, err := parseCLIInputs(
			flags{branch: "main", destRepo: "example.googlesource.com/dest,rev1"},
			[]string{"https://example.googlesource.com/foo,old,new"},
		)
		if err == nil {
			t.Fatal("expected error for schemeless -dest-repo")
		}
	})

	t.Run("rejects empty revisions in positional repo arg", func(t *testing.T) {
		t.Parallel()
		for _, arg := range []string{
			"https://example.googlesource.com/foo,,",
			"https://example.googlesource.com/foo,,new",
			"https://example.googlesource.com/foo,old,",
		} {
			if _, _, err := parseCLIInputs(flags{branch: "main"}, []string{arg}); err == nil {
				t.Errorf("parseCLIInputs(%q) = nil, want error", arg)
			}
		}
	})

	t.Run("normalizes repo and dest-repo URLs while preserving raw output key", func(t *testing.T) {
		t.Parallel()
		repos, dest, err := parseCLIInputs(
			flags{
				branch:     "main",
				destRepo:   "https://example.googlesource.com/a/dest.git/,rev1",
				destBranch: "releases/f1",
			},
			[]string{"https://example.googlesource.com/foo/,old,new"},
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got, want := repos[0].remote.String(), "https://example.googlesource.com/foo"; got != want {
			t.Errorf("repo remote = %q, want %q", got, want)
		}
		if got, want := repos[0].outputRemote(), "https://example.googlesource.com/foo/"; got != want {
			t.Errorf("repo outputRemote = %q, want %q", got, want)
		}
		if dest == nil || dest.remote.String() != "https://example.googlesource.com/dest" || dest.rev != "rev1" || dest.branch != "releases/f1" {
			t.Errorf("unexpected dest: %+v", dest)
		}
	})
}
