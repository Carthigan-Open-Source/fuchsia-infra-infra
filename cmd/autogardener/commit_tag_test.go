// Copyright 2022 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"
)

func TestHasMatchingTag(t *testing.T) {
	commitMsg := "[foo][bar] Do something\n\nBody\nBody\n\nFooter: val"
	t.Run("no matching tag", func(t *testing.T) {
		m := hasMatchingTag(commitMsg, "non-matching-test")
		if m {
			t.Errorf("Expected no matching tag, but got a match")
		}
	})

	t.Run("matching tag", func(t *testing.T) {
		m := hasMatchingTag(commitMsg, "matching-foo-test")
		if !m {
			t.Errorf("Expected matching tag, but got no match")
		}
	})

	t.Run("ignores separators", func(t *testing.T) {
		commitMsg := "[foo-bar] Do something"
		m := hasMatchingTag(commitMsg, "integration_foo_bar_test")
		if !m {
			t.Errorf("Expected matching tag, but got no match")
		}
	})
}
