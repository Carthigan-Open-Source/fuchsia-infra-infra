// Copyright 2020 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"fmt"
	"testing"
)

func TestResolve(t *testing.T) {
	tests := []struct {
		base, home, cwd, path, want string
	}{
		{"", "", "", "/f", "/f"},
		{"", "", "", "//f", "f"},
		{"", "", "", "~f", "f"},
		{"", "", "", "f", "f"},
		{"b", "h", "c", "/f", "/f"},
		{"b", "h", "c", "//f", "b/f"},
		{"b", "h", "c", "///f", "b/f"},
		{"b", "h", "c", "~f", "h/f"},
		{"b", "h", "c", "f", "c/f"},
		{"b", "h", "c", "", "c"},
	}

	for i, tt := range tests {
		testname := fmt.Sprintf("(test #%d) resolve(%q, %q, %q, %q)", i, tt.base, tt.home, tt.cwd, tt.path)
		t.Run(testname, func(t *testing.T) {
			got := resolve(tt.base, tt.home, tt.cwd, tt.path)
			if got != tt.want {
				t.Errorf("resolve(%q, %q, %q, %q): want %q, got %q",
					tt.base, tt.home, tt.cwd, tt.path, tt.want, got)
			}
		})
	}
}
