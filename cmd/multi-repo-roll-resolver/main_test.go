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
			name:   "case insensitive footer key",
			msg:    "[foo] A commit\n\nfooter: value",
			footer: "FOOTER",
			want:   []string{"value"},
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
