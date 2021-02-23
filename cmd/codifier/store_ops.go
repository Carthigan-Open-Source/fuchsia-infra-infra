// Copyright 2021 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package main

import "log"

// storeKeyValue stores the given value under the given given. The key must not
// exists already. The value is a string. If it's a list, use StoreKeyValueList.
func (p *Proc) storeKeyValue(key, value string) *Proc {
	if p == nil {
		log.Println("  storeKeyValue() error: nil receiver")
		return nil
	}
	_, ok := p.store[key].(string)
	if ok {
		log.Printf("  storeKeyValue() error: key %q already present in store", key)
		return nil
	}
	p.store[key] = value
	return p
}

// value returns the value stored under the given key else empty string if not
// present.
func (p *Proc) value(key string) string {
	if p == nil {
		log.Println("  value() error: nil receiver")
		return ""
	}
	value, ok := p.store[key].(string)
	if !ok {
		log.Printf("  value(): key %q not present in store", key)
		return ""
	}
	return value
}

// extractValue is an operator that extracts a value by key from the current
// replacement, if present. The expected k/v format is `k="v"` with single or
// double quotes and optional spaces. The key and the extracted value are
// stored.
func (p *Proc) extractValue(key string) *Proc {
	if p == nil {
		log.Println("  extractValue() error: nil receiver")
		return nil
	}
	value, err := getValue(p.replacement, key)
	if err != nil {
		log.Printf("  extractValue() error: %v", err)
		return nil
	}
	p.store[key] = value
	return p
}

// extractList is an operator that extracts a list by name from the Proc's
// replacement. The argument is the list name. The extracted list is stored
// under the name.
func (p *Proc) extractList(listName string) *Proc {
	if p == nil {
		log.Println("  extractList() error: nil receiver")
		return nil
	}
	list, err := extractNamedList(p.replacement, listName)
	if err != nil {
		log.Printf("  extractList() error: %v", err)
		return nil
	}
	if list == nil {
		log.Printf("  extractList() error: found no list named %q", listName)
		return nil
	}
	log.Printf("extractList(): list %q has %d items", listName, len(list))
	p.store[listName] = list
	return p
}

// listValue returns the list stored under the given key else nil if not
// present.
func (p *Proc) listValue(key string) []string {
	if p == nil {
		log.Println("  listValue() error: nil receiver")
		return nil
	}
	v := p.store[key]
	if v == nil {
		return nil
	}
	return v.([]string)
}

// lastItemInList returns the last item stored under the given listKey, else a
// blank string.
func (p *Proc) lastItemInList(listKey string) string {
	if p == nil {
		log.Println("  lastItemInList() error: nil receiver")
		return ""
	}
	storedList, ok := p.store[listKey].([]string)
	if !ok {
		log.Printf("  lastItemInList(): list %q not present in store", listKey)
		return ""
	}
	if len(storedList) == 0 {
		return ""
	}
	return storedList[len(storedList)-1]
}

// copyStore copies the given Proc's store into it's store. If a key already
// exists in p's store, return nil.
func (p *Proc) copyStore(q *Proc) *Proc {
	if p == nil {
		log.Println("  copyStore() error: nil receiver")
		return nil
	}
	for k, v := range q.store {
		_, ok := p.store[k]
		if ok {
			log.Printf("  copyStore() error: key %q exists in destination store", k)
			return nil
		}
		p.store[k] = v
	}
	return p
}

// clearStore copies the given Proc's store into it's store. If a key already
// exists in p's store, return nil.
func (p *Proc) clearStore() *Proc {
	if p == nil {
		log.Println("  clearStore() error: nil receiver")
		return nil
	}
	p.store = make(map[string]interface{})
	return p
}
