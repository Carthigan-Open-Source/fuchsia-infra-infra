// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import (
	"log"
	"strings"
)

// change replaces all copies of old with new in p.replacement.
func (p *Proc) change(old, new string) *Proc {
	if p == nil {
		log.Println("  change() error: nil receiver")
		return nil
	}
	p.replacement = strings.Replace(p.replacement, old, new, -1)
	return p
}

// delete removes the current scope by erasing p.replacement. applyChange() must
// be called to effect the change in the parent.
func (p *Proc) delete() *Proc {
	if p == nil {
		log.Println("  delete() error: nil receiver")
		return nil
	}
	p.replacement = ""
	return p
}

// append adds the given string to the end of p.replacement.
func (p *Proc) append(addition string) *Proc {
	if p == nil {
		log.Println("  append() error: nil receiver")
		return nil
	}
	p.replacement += addition
	return p
}

// addIfNeeded adds the given string if the key is present.
func (p *Proc) addIfNeeded(key, location, addition string) *Proc {
	if p == nil {
		log.Println("  addIfNeeded() error: nil receiver")
		return nil
	}
	rep, err := addIfNeeded(p.replacement, key, location, addition+"\n")
	if err != nil {
		log.Printf("  addIfNeeded() error: %v", err)
		return nil
	}
	p.replacement = rep
	return p
}

// removeIfNotNeeded removes the given string if the key is not present.
func (p *Proc) removeIfNotNeeded(key, removeStr string) *Proc {
	if p == nil {
		log.Println("  removeIfNotNeeded() error: nil receiver")
		return nil
	}
	rep, err := removeIfNotNeeded(p.replacement, key, removeStr+"\n")
	if err != nil {
		log.Printf("  removeIfNotNeeded() error: %v", err)
		return nil
	}
	p.replacement = rep
	return p
}

// replace sets p.replacement to the given string.
func (p *Proc) replace(replacement string) *Proc {
	if p == nil {
		log.Println("  replace() error: nil receiver")
		return nil
	}
	p.replacement = replacement
	return p
}
