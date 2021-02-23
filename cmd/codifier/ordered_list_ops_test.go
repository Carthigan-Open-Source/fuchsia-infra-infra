// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"
)

func TestListContainsOp(t *testing.T) {
	var p *Proc
	if p.listContains("l", "x") {
		t.Error("expected false to nil Proc")
	}
	p = newProcFromString("foo")
	if p.listContains("k", "x") {
		t.Error("expected false for absent key")
	}
	p.store["l"] = []string{}
	if p.listContains("l", "x") {
		t.Error("expected false due to empty list")
	}
	p.store["l"] = orderedStrings{"w", "x", "y", "z"}
	p.print(-1)
	if !p.listContains("l", "x") {
		t.Error("expected list item to be found")
	}
}
