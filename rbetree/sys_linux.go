// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

//go:build linux

package rbetree

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

func sysGetxattr(path, attr string) ([]byte, error) {
	var buf [256]byte
	n, err := unix.Getxattr(path, attr, buf[:])
	if err == nil {
		return append([]byte(nil), buf[:n]...), nil
	}
	if !errors.Is(err, syscall.ERANGE) {
		return nil, err
	}
	sz, err := unix.Getxattr(path, attr, nil)
	if err != nil {
		return nil, err
	}
	if sz <= 0 {
		return nil, nil
	}
	large := make([]byte, sz)
	n, err = unix.Getxattr(path, attr, large)
	if err != nil {
		return nil, err
	}
	return large[:n], nil
}
