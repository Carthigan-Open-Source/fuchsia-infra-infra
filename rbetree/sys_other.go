// Copyright 2026 The Fuchsia Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

//go:build !linux

package rbetree

import (
	"os"
	"syscall"
	"time"
)

func sysSetxattr(_, _ string, _ []byte) error {
	return syscall.ENOTSUP
}

func sysGetxattr(_, _ string) ([]byte, error) {
	return nil, syscall.ENOTSUP
}

func sysMknodReg(path string, perm uint32) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(perm))
	if err != nil {
		return err
	}
	return f.Close()
}

func currentUmask() uint32 {
	return 0o777 // unknown: always chmod
}

func sysLutimesNano(path string, mtime time.Time) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	return os.Chtimes(path, mtime, mtime)
}

type inodeKey struct {
	dev, ino uint64
}

func hardlinkKey(_ os.FileInfo) (inodeKey, bool) {
	return inodeKey{}, false
}
