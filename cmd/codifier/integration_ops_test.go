// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"testing"
)

func TestGNFormat(t *testing.T) {
	var p *Proc
	if p.GNFormat() != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString("foo")
	if p.GNFormat() == nil {
		t.Error("expected non-nil Proc")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
}

func TestBuild(t *testing.T) {
	var p *Proc
	if p.build() != nil {
		t.Error("expected nil Proc")
	}
}

func TestRestoreOnFail(t *testing.T) {
	var p *Proc
	if p.restoreOnFail() != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString("foo")
	if p.restoreOnFail() == nil {
		t.Error("expected non-nil Proc")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
}

func TestCommitOrRestore(t *testing.T) {
	var p *Proc
	if p.commitOrRestore("", true) != nil {
		t.Error("expected nil Proc")
	}
}

func TestCommit(t *testing.T) {
	var p *Proc
	if p.commit("", true) != nil {
		t.Error("expected nil Proc")
	}
	p = newProcFromString("foo")
	if p.commit("", true) == nil {
		t.Error("expected non-nil Proc")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
}
func TestBuildSucceeded(t *testing.T) {
	var p *Proc
	_, err := p.buildSucceeded()
	if err == nil {
		t.Error("expected error due to nil Proc")
	}

	p = newProcFromString("foo")
	s, err := p.buildSucceeded()
	if err != nil {
		t.Error("expected no error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s != false {
		t.Error("expected build failed")
	}

	p.buildSuccess = true
	s, err = p.buildSucceeded()
	if err != nil {
		t.Error("expected nil error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s == false {
		t.Error("expected build success")
	}
}

func TestTest(t *testing.T) {
	var p *Proc
	p = p.test("foo", true)
	if p != nil {
		t.Error("expected nil Proc")
	}

	p = newProcFromString("foo").test("bar", true)
	if p != nil {
		t.Error("expected nil Proc")
	}
	x := newFxTest("fff")
	if x == nil {
		t.Error("expected non-nil tester")
	}
	p.setTester(x).test("bar", true)
	if p != nil {
		t.Error("expected nil Proc") // Because test "bar" isn't present in store.
	}
}
func TestTestSucceeded(t *testing.T) {
	var p *Proc
	_, err := p.testSucceeded()
	if err == nil {
		t.Error("expected error due to nil Proc")
	}

	p = newProcFromString("foo")
	s, err := p.testSucceeded()
	if err != nil {
		t.Error("expected no error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s != false {
		t.Error("expected test failed")
	}

	p.testSuccess = true
	s, err = p.testSucceeded()
	if err != nil {
		t.Error("expected nil error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s == false {
		t.Error("expected test success")
	}
}

func TestSucceeded(t *testing.T) {
	var p *Proc
	_, err := p.success()
	if err == nil {
		t.Error("expected error due to nil Proc")
	}

	p = newProcFromString("foo")
	s, err := p.success()
	if err != nil {
		t.Error("expected no error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s != false {
		t.Error("expected test failed")
	}

	p.buildSuccess = true
	s, err = p.success()
	if err != nil {
		t.Error("expected nil error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s == true {
		t.Error("expected success false")
	}
	p.testSuccess = true
	s, err = p.success()
	if err != nil {
		t.Error("expected nil error")
	}
	if p.replacement != "foo" {
		t.Error("expected unchanged replacement")
	}
	if s == false {
		t.Error("expected success true") // Now that both are true.
	}
}

func TestAssertNoBootTest(t *testing.T) {
	var p *Proc
	p = p.assertNoBootTest("foo")
	if p != nil {
		t.Error("expected nil Proc")
	}

	p = newProcFromString("foo")
	if p == nil {
		t.Error("expected non-nil Proc")
	}
	p = p.assertNoBootTest("foo")
	if p != nil {
		t.Error("expected nil Proc") // Because test "bar" isn't present in store.
	}
}
