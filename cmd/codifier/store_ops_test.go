// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestStoreKeyValue(t *testing.T) {
	var p *Proc
	if p.storeKeyValue("k", "v") != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString("foo").storeKeyValue("k", "v")
	if p == nil {
		t.Error("expected non-nil Proc")
	}
	if p.store["k"].(string) != "v" {
		t.Error("value not stored")
	}
	p = p.storeKeyValue("k", "v2")
	if p != nil {
		t.Error("expected nil Proc due to existing key")
	}
}

func TestValue(t *testing.T) {
	var p *Proc
	if p.value("k") != "" {
		t.Error("expected blank due to nil Proc")
	}
	p = newProcFromString("foo")
	v := p.value("k")
	if v != "" {
		t.Error("expected blank due to absent key")
	}
	p.store["k"] = "v"
	v = p.value("k")
	if v != "v" {
		t.Error("expected key/value to be found")
	}
}

func TestExtractValue(t *testing.T) {
	var p *Proc
	if p.extractValue("k") != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString(`foo x="y" bar`)
	if p.extractValue("k") == nil {
		t.Error("expected non-nil Proc for absent key")
	}
	v := p.value("x")
	if v != "" {
		t.Error("expected empty key/value to be found")
	}
	p = p.extractValue("x")
	if p == nil {
		t.Error("expected non-nil Proc")
	}
	v = p.value("x")
	if v != "y" {
		t.Error("expected key/value to be found")
	}
}
func TestExtractListOp(t *testing.T) {
	var p *Proc
	if p.extractList("l") != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString(`foo l= [ w, x, y ,z]" bar`)
	if p.extractList("k") != nil {
		t.Error("expected nil Proc for absent key")
	}
	l := p.value("l")
	if l != "" {
		t.Error("expected empty key/value to be found")
	}
	p = p.extractList("l")
	if p == nil {
		t.Error("expected non-nil Proc")
	}
	sl := p.listValue("l")
	if !cmp.Equal(sl, []string{"w", "x", "y", "z"}) {
		t.Error("expected list to be found")
	}
}

func TestListValue(t *testing.T) {
	var p *Proc
	if p.listValue("l") != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString("foo")
	if p.listValue("k") != nil {
		t.Error("expected nil Proc for absent key")
	}
	p.store["l"] = []string{"w", "x", "y", "z"}
	sl := p.listValue("l")
	if !cmp.Equal(sl, []string{"w", "x", "y", "z"}) {
		t.Error("expected list to be found")
	}
}

func TestLastItemInList(t *testing.T) {
	var p *Proc
	if p.lastItemInList("l") != "" {
		t.Error("expected blank due to nil Proc")
	}
	p = newProcFromString("foo")
	if p.lastItemInList("k") != "" {
		t.Error("expected blank for absent key")
	}
	p.store["l"] = []string{}
	li := p.lastItemInList("l")
	if li != "" {
		t.Error("expected blank list to be found")
	}
	p.store["l"] = []string{"w", "x", "y", "z"}
	li = p.lastItemInList("l")
	if li != "z" {
		t.Error("expected list item to be found")
	}
}

func TestCopyStore(t *testing.T) {
	var p *Proc
	if p.copyStore(newProc()) != nil {
		t.Error("expected nil Proc")
	}
	p = newProc()
	q := newProc()
	if len(p.store) != 0 { // Initially empty.
		t.Error("copyStore failed on initial store length")
	}
	p = p.copyStore(q)
	if len(p.store) != 0 { // Copied empty.
		t.Error("copyStore failed on initial store length")
	}
	q.store["k1"] = "v1"
	q.store["k2"] = "v2"
	p = p.copyStore(q)
	if len(p.store) != 2 {
		t.Error("copyStore failed on store length")
	}
	for k, v := range p.store {
		if q.store[k] != v {
			t.Error("copyStore failed on store")
		}
	}
}

func TestClearStore(t *testing.T) {
	var p *Proc
	if p.clearStore() != nil {
		t.Error("expected nil Proc")
	}
	p = newProc()
	p = p.clearStore()
	if len(p.store) != 0 {
		t.Error("clearStore failed on initial store length")
	}
	p.store["k1"] = "v1"
	p.store["k2"] = "v2"
	if len(p.store) != 2 {
		t.Error("copy failed on store d")
	}
	p = p.clearStore()
	if len(p.store) != 0 {
		t.Error("clearStore failed on store length")
	}
}
