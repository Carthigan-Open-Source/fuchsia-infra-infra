// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package codifier

import (
	"fmt"
	"log"
	"regexp"
	"strings"
)

// Change replaces all copies of old with new in p.replacement.
func (p *Proc) Change(old, new string) *Proc {
	if p == nil {
		log.Println("  Change() error: nil receiver")
		return nil
	}
	p.replacement = strings.Replace(p.replacement, old, new, -1)
	return p
}

// Delete removes the current scope by erasing p.replacement. applyChange() must
// be called to effect the change in the parent.
func (p *Proc) Delete() *Proc {
	if p == nil {
		log.Println("  Delete() error: nil receiver")
		return nil
	}
	p.replacement = ""
	return p
}

// Append adds the given string to the end of p.replacement.
func (p *Proc) Append(addition string) *Proc {
	if p == nil {
		log.Println("  Append() error: nil receiver")
		return nil
	}
	p.replacement += addition
	return p
}

func (p *Proc) SetValue(key, value string) *Proc {
	if p == nil {
		log.Println("  SetValue() error: nil receiver")
		return nil
	}
	v, err := getValue(p.replacement, key)
	if err != nil {
		fmt.Printf("  SetValue() error: %v", err)
		return nil
	}
	if v == "" {
		reStr := "(?s)^([^{]*{)(.*})$"
		r, err := regexp.Compile(reStr)
		if err != nil {
			log.Fatalf("SetValue(): could not compile regex (%q): %v", reStr, err)
		}
		p.replacement = r.ReplaceAllString(p.replacement, fmt.Sprintf("$1 %s = %s $2", key, value))
	} else {
		reStr := fmt.Sprintf(`(?s)(.*%s\s*=\s*)['"]?[_\-\p{L}\p{N}\p{S}]+['"]?(.*)$`, key)
		r, err := regexp.Compile(reStr)
		if err != nil {
			log.Fatalf("SetValue(): could not compile regex (%q): %v", reStr, err)
		}
		p.replacement = r.ReplaceAllString(p.replacement, fmt.Sprintf("$1%s$2", value))
	}
	return p
}

// AddIfNeeded adds the given string if the key is present.
func (p *Proc) AddIfNeeded(key, location, addition string) *Proc {
	if p == nil {
		log.Println("  AddIfNeeded() error: nil receiver")
		return nil
	}
	rep, err := addIfNeeded(p.replacement, key, location, addition+"\n")
	if err != nil {
		log.Printf("  AddIfNeeded() error: %s", err)
		return nil
	}
	p.replacement = rep
	return p
}

// RemoveIfNotNeeded removes the given string if the key is not present.
func (p *Proc) RemoveIfNotNeeded(key, removeStr string) *Proc {
	if p == nil {
		log.Println("  RemoveIfNotNeeded() error: nil receiver")
		return nil
	}
	rep, err := removeIfNotNeeded(p.replacement, key, removeStr+"\n")
	if err != nil {
		log.Printf("  RemoveIfNotNeeded() error: %s", err)
		return nil
	}
	p.replacement = rep
	return p
}

// Replace sets p.replacement to the given string.
func (p *Proc) Replace(replacement string) *Proc {
	if p == nil {
		log.Println("  Replace() error: nil receiver")
		return nil
	}
	p.replacement = replacement
	return p
}
